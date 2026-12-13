package tailscale

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/netip"
	"os/exec"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/pancpp/nanotail-portal/conf"
)

var (
	hostnamePattern = regexp.MustCompile(`^[a-zA-Z0-9](?:[a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?$`)
)

type Runner interface {
	Run(context.Context, string, ...string) ([]byte, error)
}

type execRunner struct{}

func (execRunner) Run(ctx context.Context, binary string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, binary, args...)
	cmd.WaitDelay = time.Second
	data, err := cmd.Output()
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	return data, err
}

// Options configures the package. A nil field keeps its feature disabled or
// selects the default.
type Options struct {
	// Runner executes the tailscale CLI; nil runs the configured binary.
	Runner Runner
	// SubnetDefaults and DetectSubnets advertise the local LAN once by default.
	SubnetDefaults SubnetDefaultsStore
	DetectSubnets  func(context.Context) ([]string, error)
	// LoadOAuth enables OAuth route approval and peer-relay policy updates.
	LoadOAuth func(context.Context) (OAuthCredentials, error)
	// HTTPClient carries Tailscale API requests; nil uses a default client.
	HTTPClient *http.Client
}

// Package state. Init replaces all of it; device mutations are serialized
// through gMutations and pings are limited by gPings.
var (
	gBinary    = "tailscale"
	gSocket    string
	gTimeout          = 15 * time.Second
	gRunner    Runner = execRunner{}
	gMutations        = make(chan struct{}, 1)
	gPings            = make(chan struct{}, 4)
	// Protected by gMutations; authentication URLs are never retained here.
	gKeyRenewal     *keyRenewalAttempt
	gSubnetDefaults SubnetDefaultsStore
	gDetectSubnets  func(context.Context) ([]string, error)
	gAPI            *apiClient // set when Options.LoadOAuth is given
	gApproval       *routeApproval
)

// Init configures the package for the tailscale_binary and tailscale_socket
// settings, with tailscale_timeout bounding each command (15s if invalid). It
// resets all state, so call it once before any other function or worker.
func Init(opts Options) {
	timeout, err := time.ParseDuration(conf.GetString("tailscale_timeout"))
	if err != nil || timeout <= 0 {
		timeout = 15 * time.Second
	}
	gBinary, gSocket, gTimeout = conf.GetString("tailscale_binary"), conf.GetString("tailscale_socket"), timeout
	gRunner = opts.Runner
	if gRunner == nil {
		gRunner = execRunner{}
	}
	gMutations, gPings = make(chan struct{}, 1), make(chan struct{}, 4)
	gKeyRenewal = nil
	gUpdateMu.Lock()
	gUpdateLatest, gUpdateCheckedAt = "", nil
	gUpdateMu.Unlock()
	gSubnetDefaults, gDetectSubnets = opts.SubnetDefaults, opts.DetectSubnets
	gAPI, gApproval = nil, nil
	if opts.LoadOAuth != nil {
		gAPI, gApproval = newAPIClient(opts.LoadOAuth, opts.HTTPClient), &routeApproval{}
	}
}

func run(ctx context.Context, args ...string) ([]byte, error) {
	if gSocket != "" {
		args = append([]string{"--socket=" + gSocket}, args...)
	}
	data, err := gRunner.Run(ctx, gBinary, args...)
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if err != nil {
		// Do not return command output; it can contain daemon credentials.
		return nil, fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	return data, nil
}

type Peer struct {
	ID                  string
	NodeID              int64
	PublicKey           string
	Hostname            string
	DNSName             string
	OS                  string
	UserID              int64
	IPs                 []string
	AllowedIPs          []string
	Tags                []string
	Addrs               []string
	CurAddr             string
	Relay               string
	PeerRelay           string
	Online              bool
	Active              bool
	ExitNode            bool
	ExitNodeOption      bool
	RxBytes             int64
	TxBytes             int64
	Created             time.Time
	LastWrite           *time.Time
	LastSeen            *time.Time
	LastHandshake       *time.Time
	KeyExpiry           *time.Time
	PeerAPIURL          []string
	TaildropTarget      int32
	NoFileSharingReason string
	CapMap              map[string]any
	InNetworkMap        bool
	InMagicSock         bool
	InEngine            bool
}

type rawPeer struct {
	ID, PublicKey, HostName, DNSName, OS          string
	NodeID, UserID                                int64
	TailscaleIPs, AllowedIPs, Tags, Addrs         []string
	CurAddr, Relay, PeerRelay                     string
	Online, Active, ExitNode, ExitNodeOption      bool
	RxBytes, TxBytes                              int64
	Created                                       time.Time
	LastWrite, LastSeen, LastHandshake, KeyExpiry *time.Time
	PeerAPIURL                                    []string
	TaildropTarget                                int32
	NoFileSharingReason                           string
	CapMap                                        map[string]any
	InNetworkMap, InMagicSock, InEngine           bool
}

func (p rawPeer) peer() Peer {
	return Peer{
		ID: p.ID, Hostname: p.HostName, DNSName: p.DNSName, OS: p.OS, IPs: nonNil(p.TailscaleIPs),
		NodeID: p.NodeID, PublicKey: p.PublicKey, UserID: p.UserID,
		AllowedIPs: nonNil(p.AllowedIPs), Tags: nonNil(p.Tags), Addrs: p.Addrs,
		CurAddr: p.CurAddr, Relay: p.Relay, PeerRelay: p.PeerRelay,
		Online: p.Online, Active: p.Active, ExitNode: p.ExitNode, ExitNodeOption: p.ExitNodeOption,
		RxBytes: p.RxBytes, TxBytes: p.TxBytes, Created: p.Created,
		LastWrite: knownTime(p.LastWrite), LastSeen: knownTime(p.LastSeen),
		LastHandshake: knownTime(p.LastHandshake), KeyExpiry: knownTime(p.KeyExpiry),
		PeerAPIURL: nonNil(p.PeerAPIURL), TaildropTarget: p.TaildropTarget,
		NoFileSharingReason: p.NoFileSharingReason, CapMap: p.CapMap,
		InNetworkMap: p.InNetworkMap, InMagicSock: p.InMagicSock, InEngine: p.InEngine,
	}
}

// Tailscale uses zero timestamps for unknown times.
func knownTime(value *time.Time) *time.Time {
	if value == nil || value.IsZero() {
		return nil
	}
	return value
}

type Tailnet struct {
	Name            string
	MagicDNSSuffix  string
	MagicDNSEnabled bool
}

type DNSRecord struct {
	Name  string
	Type  string
	Value string
}

type ClientVersion struct {
	RunningLatest        bool
	LatestVersion        string
	UrgentSecurityUpdate bool
	Notify               bool
	NotifyURL            string
	NotifyText           string
}

type Status struct {
	Version        string
	TUN            bool
	BackendState   string
	HaveNodeKey    bool
	AuthURL        string
	IPs            []string
	Health         []string
	Tailnet        string
	MagicDNSSuffix string
	CurrentTailnet *Tailnet
	CertDomains    []string
	ExtraRecords   []DNSRecord
	ClientVersion  *ClientVersion
	Self           *Peer
	Peers          []Peer
	RxBytes        int64
	TxBytes        int64
	ObservedAt     time.Time
}

func GetStatus(ctx context.Context) (Status, error) {
	ctx, cancel := context.WithTimeout(ctx, gTimeout)
	defer cancel()
	data, err := run(ctx, "status", "--json")
	if err != nil {
		return Status{}, err
	}
	var raw struct {
		Version, BackendState, AuthURL string
		TUN, HaveNodeKey               bool
		TailscaleIPs, Health           []string
		MagicDNSSuffix                 string
		CurrentTailnet                 *Tailnet
		CertDomains                    []string
		ExtraRecords                   []DNSRecord
		ClientVersion                  *ClientVersion
		Self                           *rawPeer
		Peer                           map[string]*rawPeer
	}
	if err := json.Unmarshal(data, &raw); err != nil || raw.BackendState == "" {
		return Status{}, ErrInvalidOutput
	}
	status := Status{
		Version: raw.Version, BackendState: raw.BackendState, AuthURL: raw.AuthURL,
		TUN: raw.TUN, HaveNodeKey: raw.HaveNodeKey, MagicDNSSuffix: raw.MagicDNSSuffix,
		CurrentTailnet: raw.CurrentTailnet, CertDomains: raw.CertDomains,
		ExtraRecords: raw.ExtraRecords, ClientVersion: raw.ClientVersion,
		IPs: nonNil(raw.TailscaleIPs), Health: nonNil(raw.Health), Peers: []Peer{}, ObservedAt: time.Now().UTC(),
	}
	if raw.CurrentTailnet != nil {
		status.Tailnet = raw.CurrentTailnet.Name
	}
	if raw.Self != nil {
		self := raw.Self.peer()
		status.Self = &self
	}
	for _, peer := range raw.Peer {
		if peer != nil {
			status.Peers = append(status.Peers, peer.peer())
			status.RxBytes += peer.RxBytes
			status.TxBytes += peer.TxBytes
		}
	}
	sort.Slice(status.Peers, func(i, j int) bool {
		if status.Peers[i].Hostname == status.Peers[j].Hostname {
			return status.Peers[i].ID < status.Peers[j].ID
		}
		return status.Peers[i].Hostname < status.Peers[j].Hostname
	})
	return status, nil
}

type Config struct {
	WantRunning            bool
	Hostname               string
	AcceptDNS              bool
	AcceptRoutes           bool
	ShieldsUp              bool
	ExitNode               string
	ExitNodeID             string
	ExitNodeAllowLANAccess bool
	AdvertiseRoutes        []string
	AdvertiseExitNode      bool
	SNATEnabled            bool
	RelayServerPort        *uint16
	// AutoUpdate reports whether tailscaled applies updates automatically.
	AutoUpdate bool
	exitRoutes []string
}

func GetConfig(ctx context.Context) (Config, error) {
	ctx, cancel := context.WithTimeout(ctx, gTimeout)
	defer cancel()
	data, err := run(ctx, "debug", "prefs")
	if err != nil {
		return Config{}, err
	}
	// Read only allowlisted preferences; Persist contains private keys and must
	// never be forwarded to the browser. debug prefs supports older clients
	// that predate tailscale get.
	var raw struct {
		WantRunning                                          *bool
		Hostname                                             string
		CorpDNS, RouteAll, ShieldsUp, ExitNodeAllowLANAccess bool
		ExitNodeIP, ExitNodeID                               string
		AdvertiseRoutes                                      []string
		NoSNAT                                               bool
		RelayServerPort                                      *uint16
		// Apply is an optional boolean, true or "true" when enabled.
		AutoUpdate struct{ Apply json.RawMessage }
	}
	if err := json.Unmarshal(data, &raw); err != nil || raw.WantRunning == nil {
		return Config{}, ErrInvalidOutput
	}
	result := Config{
		WantRunning: *raw.WantRunning, Hostname: raw.Hostname, AcceptDNS: raw.CorpDNS,
		AcceptRoutes: raw.RouteAll, ShieldsUp: raw.ShieldsUp, ExitNode: raw.ExitNodeIP,
		ExitNodeID:             raw.ExitNodeID,
		ExitNodeAllowLANAccess: raw.ExitNodeAllowLANAccess, AdvertiseRoutes: []string{},
		SNATEnabled:     !raw.NoSNAT,
		RelayServerPort: raw.RelayServerPort,
		AutoUpdate:      strings.Trim(string(raw.AutoUpdate.Apply), `"`) == "true",
	}
	for _, route := range raw.AdvertiseRoutes {
		if route == "0.0.0.0/0" || route == "::/0" {
			result.AdvertiseExitNode = true
			result.exitRoutes = append(result.exitRoutes, route)
		} else {
			result.AdvertiseRoutes = append(result.AdvertiseRoutes, route)
		}
	}
	return result, nil
}

// configUpdate builds a "tailscale set" command for the exit-node role and
// subnet routes. Pointer fields distinguish an omitted setting from false or
// an empty value.
type configUpdate struct {
	ExitNode               *string
	ExitNodeAllowLANAccess *bool
	AdvertiseRoutes        *[]string
	AdvertiseExitNode      *bool
}

func (u configUpdate) args() ([]string, error) {
	args := []string{"set"}
	for _, option := range []struct {
		name  string
		value *bool
	}{
		{"exit-node-allow-lan-access", u.ExitNodeAllowLANAccess}, {"advertise-exit-node", u.AdvertiseExitNode},
	} {
		if option.value != nil {
			args = append(args, "--"+option.name+"="+strconv.FormatBool(*option.value))
		}
	}
	if u.ExitNode != nil {
		// Only addresses and DNS names are accepted, never arbitrary CLI flags.
		value := *u.ExitNode
		_, ipErr := netip.ParseAddr(value)
		validName := len(value) <= 253 && value != ""
		for _, label := range strings.Split(value, ".") {
			validName = validName && hostnamePattern.MatchString(label)
		}
		if value != "" && ipErr != nil && !validName {
			return nil, fmt.Errorf("%w: exit_node must be an IP address, DNS name or empty string", ErrInvalidConfig)
		}
		args = append(args, "--exit-node="+value)
	}
	if u.AdvertiseRoutes != nil {
		if len(*u.AdvertiseRoutes) > 64 {
			return nil, fmt.Errorf("%w: at most 64 subnet routes may be advertised", ErrInvalidConfig)
		}
		for _, value := range *u.AdvertiseRoutes {
			prefix, err := netip.ParsePrefix(value)
			if err != nil || prefix != prefix.Masked() || prefix.Bits() == 0 {
				return nil, fmt.Errorf("%w: routes must be canonical subnet CIDRs; use advertise_exit_node for default routes", ErrInvalidConfig)
			}
		}
		args = append(args, "--advertise-routes="+strings.Join(*u.AdvertiseRoutes, ","))
	}
	if len(args) == 1 {
		return nil, fmt.Errorf("%w: provide at least one setting", ErrInvalidConfig)
	}
	return args, nil
}

func nonNil(values []string) []string {
	if values == nil {
		return []string{}
	}
	return values
}
