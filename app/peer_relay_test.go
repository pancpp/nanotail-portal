package app

import (
	"encoding/json"
	"errors"
	"slices"
	"testing"

	"github.com/pancpp/nanotail-portal/app/graph"
	"github.com/pancpp/nanotail-portal/auth"
	"github.com/pancpp/nanotail-portal/tailscale"
)

func TestPeerRelayMutation(t *testing.T) {
	admin, regular := setupTailscaleUsers(t)
	disable := []string{"set", "--relay-server-port="}
	for _, tc := range []struct {
		name  string
		pid   int64
		input string
		setup func(*fakeTailscale)
		want  string
		write []string
	}{
		{name: "disable", pid: admin.PID, input: "enabled:false", write: disable},
		{name: "already disabled", pid: admin.PID, input: "enabled:false", setup: func(f *fakeTailscale) { delete(f.prefs, "RelayServerPort") }},
		{name: "regular", pid: regular.PID, input: "enabled:false", want: graph.ErrPeerRelayAdmin.Error()},
		{name: "no identity", input: "enabled:false", want: auth.ErrUnauthorized.Error()},
		{name: "deleted", pid: 99999, input: "enabled:false", want: auth.ErrUnauthorized.Error()},
		{name: "invalid port", pid: admin.PID, input: "enabled:true,port:0", want: tailscale.ErrPeerRelayPort.Error()},
		// Enabling first grants relay access in the tailnet policy, which needs OAuth.
		{name: "no OAuth credentials", pid: admin.PID, input: "enabled:true", want: tailscale.ErrPeerRelayCredentials.Error()},
		{name: "read failed", pid: admin.PID, input: "enabled:false", setup: func(f *fakeTailscale) { f.fail["prefs"] = errors.New("private daemon output") }, want: tailscale.ErrPeerRelayUnavailable.Error()},
		{name: "unknown outcome", pid: admin.PID, input: "enabled:false", setup: func(f *fakeTailscale) { f.fail["set"] = errors.New("private daemon output") }, want: tailscale.ErrPeerRelayApply.Error(), write: disable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fake := useFakeTailscale(t)
			fake.prefs["RelayServerPort"] = tailscale.DefaultPeerRelayPort
			if tc.setup != nil {
				tc.setup(fake)
			}
			result := tailscaleGraphQL(t, tc.pid, "mutation { setPeerRelay(input:{"+tc.input+"}) }", nil)
			requireGraphQLResult(t, result, `{"setPeerRelay":true}`, tc.want)
			if tc.write == nil && len(fake.writes) != 0 || tc.write != nil && !slices.EqualFunc(fake.writes, [][]string{tc.write}, slices.Equal) {
				t.Fatalf("writes=%v, want %v", fake.writes, tc.write)
			}
		})
	}
}

func TestPeerRelayRoutingMapping(t *testing.T) {
	for _, port := range []*uint16{nil, new(uint16(0)), new(uint16(40001))} {
		fake := useFakeTailscale(t)
		if port != nil {
			fake.prefs["RelayServerPort"] = *port
		}
		result := tailscaleGraphQL(t, 1, `{tailscaleRouting{peerRelayEnabled peerRelayPort}}`, nil)
		var data struct {
			TailscaleRouting struct {
				PeerRelayEnabled bool
				PeerRelayPort    *uint16
			}
		}
		if err := json.Unmarshal(result["data"], &data); err != nil {
			t.Fatal(err)
		}
		got := data.TailscaleRouting
		if got.PeerRelayEnabled != (port != nil) || (got.PeerRelayPort == nil) != (port == nil) || (port != nil && *got.PeerRelayPort != *port) {
			t.Fatalf("mapping: %s", result["data"])
		}
	}
}
