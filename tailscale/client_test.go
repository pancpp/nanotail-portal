package tailscale

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"
)

type runnerFunc func(context.Context, string, ...string) ([]byte, error)

func (f runnerFunc) Run(ctx context.Context, binary string, args ...string) ([]byte, error) {
	return f(ctx, binary, args...)
}

func TestStatus(t *testing.T) {
	setup("/usr/bin/tailscale", "/run/tailscale.sock", time.Second, runnerFunc(func(_ context.Context, binary string, args ...string) ([]byte, error) {
		if binary != "/usr/bin/tailscale" || !reflect.DeepEqual(args, []string{"--socket=/run/tailscale.sock", "status", "--json"}) {
			t.Fatalf("unexpected command: %s %v", binary, args)
		}
		return []byte(`{"Version":"1.96.0","BackendState":"Running","TailscaleIPs":["100.64.0.1"],"CurrentTailnet":{"Name":"example.test"},"Self":{"ID":"self","HostName":"nanopi","KeyExpiry":"2027-01-01T00:00:00Z"},"Peer":{"b":{"ID":"b","HostName":"phone","Online":true,"RxBytes":30,"TxBytes":40},"a":{"ID":"a","HostName":"desktop","Online":false,"RxBytes":10,"TxBytes":20},"nil":null}}`), nil
	}))
	s, err := GetStatus(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if s.BackendState != "Running" || s.Self.Hostname != "nanopi" || s.Self.KeyExpiry == nil || s.Tailnet != "example.test" {
		t.Fatalf("bad status: %+v", s)
	}
	if len(s.Peers) != 2 || s.Peers[0].Hostname != "desktop" || s.RxBytes != 40 || s.TxBytes != 60 {
		t.Fatalf("bad peers: %+v", s)
	}
	if s.Health == nil {
		t.Fatal("health should encode as an array")
	}
}

func TestLoggedOutStatusAndInvalidOutput(t *testing.T) {
	for _, tc := range []struct {
		data  string
		valid bool
	}{
		{`{"BackendState":"NeedsLogin","AuthURL":"https://login.tailscale.com/a/test"}`, true},
		{`null`, false}, {`{}`, false}, {`bad`, false},
	} {
		setup("tailscale", "", time.Second, runnerFunc(func(context.Context, string, ...string) ([]byte, error) { return []byte(tc.data), nil }))
		s, err := GetStatus(context.Background())
		if tc.valid && (err != nil || s.AuthURL == "" || s.Peers == nil || s.Self != nil) {
			t.Fatalf("logged-out status: %+v %v", s, err)
		}
		if tc.valid && (s.CurrentTailnet != nil || s.CertDomains != nil || s.ExtraRecords != nil || s.ClientVersion != nil) {
			t.Fatalf("absent status metadata must remain nil: %+v", s)
		}
		if !tc.valid && !errors.Is(err, ErrInvalidOutput) {
			t.Fatalf("accepted invalid output: %s", tc.data)
		}
	}
}

func TestStatusExpandedFields(t *testing.T) {
	data, err := os.ReadFile("testdata/status.json")
	if err != nil {
		t.Fatal(err)
	}
	setup("tailscale", "", time.Second, runnerFunc(func(context.Context, string, ...string) ([]byte, error) {
		return data, nil
	}))
	s, err := GetStatus(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if !s.TUN || !s.HaveNodeKey || s.Version != "1.102.4" || s.MagicDNSSuffix != "example.ts.net" ||
		s.CurrentTailnet == nil || !s.CurrentTailnet.MagicDNSEnabled || s.CurrentTailnet.Name != s.Tailnet ||
		s.CurrentTailnet.MagicDNSSuffix != s.MagicDNSSuffix {
		t.Fatalf("status fields were lost: %+v", s)
	}
	if !reflect.DeepEqual(s.CertDomains, []string{"nanotail.example.ts.net"}) ||
		!reflect.DeepEqual(s.ExtraRecords, []DNSRecord{{Name: "service.example.test", Type: "A", Value: "100.64.0.2"}}) ||
		!reflect.DeepEqual(s.ClientVersion, &ClientVersion{LatestVersion: "1.102.5", UrgentSecurityUpdate: true,
			Notify: true, NotifyURL: "https://tailscale.com/download", NotifyText: "Update available"}) {
		t.Fatalf("status metadata was lost: %+v", s)
	}
	if len(s.Peers) != 2 || s.Peers[0].ID != "peer-a" || s.Peers[1].ID != "peer-z" ||
		s.RxBytes != 5000000017 || s.TxBytes != 6000000029 {
		t.Fatalf("peers were not sorted or totaled correctly: %+v", s)
	}
	if s.Self == nil || s.Self.LastWrite != nil || s.Self.LastSeen != nil || s.Self.LastHandshake != nil || s.Self.KeyExpiry != nil {
		t.Fatalf("unknown timestamps must be nil: %+v", s.Self)
	}
	for _, peer := range []*Peer{s.Self, &s.Peers[1]} {
		if peer.IPs == nil || peer.AllowedIPs == nil || peer.Tags == nil || peer.PeerAPIURL == nil {
			t.Fatalf("required lists must be non-nil: %+v", peer)
		}
	}
}

func TestConfigDoesNotExposeKeys(t *testing.T) {
	setup("tailscale", "", time.Second, runnerFunc(func(_ context.Context, _ string, args ...string) ([]byte, error) {
		if !reflect.DeepEqual(args, []string{"debug", "prefs"}) {
			t.Fatal(args)
		}
		return []byte(`{"WantRunning":true,"Hostname":"nanopi","CorpDNS":true,"RouteAll":false,"ExitNodeIP":"100.64.0.9","AdvertiseRoutes":["0.0.0.0/0","::/0","192.168.1.0/24"],"Persist":{"PrivateNodeKey":"do-not-export"}}`), nil
	}))
	cfg, err := GetConfig(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.AdvertiseExitNode || !cfg.AcceptDNS || cfg.AcceptRoutes || len(cfg.AdvertiseRoutes) != 1 {
		t.Fatalf("bad config: %+v", cfg)
	}
	data, _ := json.Marshal(cfg)
	if strings.Contains(string(data), "do-not-export") || strings.Contains(string(data), "Persist") {
		t.Fatal("private keys leaked")
	}
}

func TestConfigUpdateArgs(t *testing.T) {
	empty, off, on := "", false, true
	noRoutes := []string{}
	args, err := configUpdate{ExitNode: &empty, ExitNodeAllowLANAccess: &off, AdvertiseExitNode: &on, AdvertiseRoutes: &noRoutes}.args()
	want := []string{"set", "--exit-node-allow-lan-access=false", "--advertise-exit-node=true", "--exit-node=", "--advertise-routes="}
	if err != nil || !reflect.DeepEqual(args, want) {
		t.Fatalf("args = %v, %v; want %v", args, err, want)
	}
	injection := "$(touch /tmp/bad)"
	for name, update := range map[string]configUpdate{
		"empty":           {},
		"flag exit node":  {ExitNode: &injection},
		"host bits":       {AdvertiseRoutes: &[]string{"192.168.1.1/24"}},
		"default route":   {AdvertiseRoutes: &[]string{"0.0.0.0/0"}},
		"malformed route": {AdvertiseRoutes: &[]string{"bad"}},
	} {
		if _, err := update.args(); !errors.Is(err, ErrInvalidConfig) {
			t.Errorf("%s: err = %v, want ErrInvalidConfig", name, err)
		}
	}
}

func TestTimeoutAndUnavailable(t *testing.T) {
	setup("tailscale", "", time.Millisecond, runnerFunc(func(ctx context.Context, _ string, _ ...string) ([]byte, error) {
		<-ctx.Done()
		return nil, ctx.Err()
	}))
	if _, err := GetStatus(context.Background()); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
	setup("tailscale", "", time.Second, runnerFunc(func(context.Context, string, ...string) ([]byte, error) { return nil, errors.New("secret diagnostic") }))
	if _, err := GetStatus(context.Background()); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("command failure = %v, want ErrUnavailable", err)
	}
}

// setup configures the package for one test, with explicit CLI settings.
func setup(binary, socket string, timeout time.Duration, runner Runner) {
	Init(Options{Runner: runner})
	gBinary, gSocket, gTimeout = binary, socket, timeout
}

// setupOAuth is setup with OAuth route approval and peer-relay policy enabled.
func setupOAuth(binary, socket string, timeout time.Duration, runner Runner, load func(context.Context) (OAuthCredentials, error), client *http.Client) {
	Init(Options{Runner: runner, LoadOAuth: load, HTTPClient: client})
	gBinary, gSocket, gTimeout = binary, socket, timeout
}
