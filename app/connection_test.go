package app

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/pancpp/nanotail-portal/app/graph"
	"github.com/pancpp/nanotail-portal/auth"
	"github.com/pancpp/nanotail-portal/tailscale"
)

func TestSetTailscaleEnabledGraphQL(t *testing.T) {
	admin, regular := setupTailscaleUsers(t)
	for _, tc := range []struct {
		name    string
		pid     int64
		enabled bool
		setup   func(*fakeTailscale)
		want    string
		write   string
	}{
		{name: "enable", pid: admin.PID, enabled: true, setup: func(f *fakeTailscale) { f.prefs["WantRunning"] = false }, write: "up"},
		{name: "disable", pid: admin.PID, write: "down"},
		{name: "regular", pid: regular.PID, want: graph.ErrConnectionAdmin.Error()},
		{name: "missing identity", want: auth.ErrUnauthorized.Error()},
		{name: "deleted identity", pid: 99999, want: auth.ErrUnauthorized.Error()},
		{name: "needs enrollment", pid: admin.PID, enabled: true, setup: func(f *fakeTailscale) {
			f.prefs["WantRunning"] = false
			f.status = map[string]any{"BackendState": "NeedsLogin"}
		}, want: tailscale.ErrConnectionLogin.Error()},
		{name: "read failed", pid: admin.PID, setup: func(f *fakeTailscale) { f.fail["prefs"] = errors.New("private daemon output") }, want: tailscale.ErrConnectionUnavailable.Error()},
		{name: "unknown outcome", pid: admin.PID, setup: func(f *fakeTailscale) { f.fail["down"] = errors.New("private daemon output") }, want: tailscale.ErrConnectionApply.Error(), write: "down"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fake := useFakeTailscale(t)
			if tc.setup != nil {
				tc.setup(fake)
			}
			result := tailscaleGraphQL(t, tc.pid, `mutation SetTailscaleEnabled($enabled:Boolean!) { setTailscaleEnabled(enabled:$enabled) }`, map[string]any{"enabled": tc.enabled})
			requireGraphQLResult(t, result, `{"setTailscaleEnabled":true}`, tc.want)
			if tc.write == "" && len(fake.writes) != 0 || tc.write != "" && !slices.EqualFunc(fake.writes, [][]string{{tc.write}}, slices.Equal) {
				t.Fatalf("writes=%v, want %q", fake.writes, tc.write)
			}
			if tc.pid != admin.PID && len(fake.commands) != 0 {
				t.Fatalf("unauthorized request reached tailscale: %v", fake.commands)
			}
		})
	}
}

func TestConnectionGraphQLRead(t *testing.T) {
	query := `{ tailscaleConnection { enabled backendState canEnable } }`
	fake := useFakeTailscale(t)
	fake.prefs["WantRunning"] = false
	fake.status["BackendState"] = "Stopped"
	requireGraphQLResult(t, tailscaleGraphQL(t, 1, query, nil), `{"tailscaleConnection":{"enabled":false,"backendState":"Stopped","canEnable":true}}`, "")
	fake.fail["prefs"] = errors.New("private preferences")
	result := tailscaleGraphQL(t, 1, query, nil)
	if !strings.Contains(string(result["errors"]), tailscale.ErrConnectionUnavailable.Error()) || strings.Contains(string(result["errors"]), "private") {
		t.Fatalf("result=%s", result)
	}
}
