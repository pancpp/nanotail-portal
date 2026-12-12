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

func TestSetRoutingGraphQL(t *testing.T) {
	admin, regular := setupTailscaleUsers(t)
	for _, tc := range []struct {
		name   string
		pid    int64
		routes []string
		setup  func(*fakeTailscale)
		want   string
		write  bool
	}{
		{name: "advertise", pid: admin.PID, routes: []string{"192.168.42.0/24"}, write: true},
		{name: "withdraw while stopped", pid: admin.PID, routes: []string{}, setup: func(f *fakeTailscale) { f.status["BackendState"] = "Stopped" }, write: true},
		{name: "regular user", pid: regular.PID, routes: []string{}, want: graph.ErrRoutingAdmin.Error()},
		{name: "no identity", routes: []string{}, want: auth.ErrUnauthorized.Error()},
		{name: "deleted user", pid: 99999, routes: []string{}, want: auth.ErrUnauthorized.Error()},
		{name: "invalid routes", pid: admin.PID, routes: []string{"192.168.42.1/24"}, want: tailscale.ErrSubnetRoutesInvalid.Error()},
		{name: "stopped", pid: admin.PID, routes: []string{"192.168.42.0/24"}, setup: func(f *fakeTailscale) { f.status["BackendState"] = "Stopped" }, want: tailscale.ErrRoutingStopped.Error()},
		{name: "read failure", pid: admin.PID, routes: []string{"192.168.42.0/24"}, setup: func(f *fakeTailscale) { f.fail["status"] = errors.New("private daemon output") }, want: tailscale.ErrRoutingUnavailable.Error()},
		{name: "unknown outcome", pid: admin.PID, routes: []string{"192.168.42.0/24"}, setup: func(f *fakeTailscale) { f.fail["set"] = errors.New("private daemon output") }, want: tailscale.ErrRoutingApply.Error(), write: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fake := useFakeTailscale(t)
			if tc.setup != nil {
				tc.setup(fake)
			}
			result := tailscaleGraphQL(t, tc.pid, `mutation SetRouting($input: RoutingInput!) {setRouting(input:$input)}`, map[string]any{"input": map[string]any{"subnetRoutes": tc.routes}})
			requireGraphQLResult(t, result, `{"setRouting":true}`, tc.want)
			if tc.write != (len(fake.writes) == 1) || len(fake.writes) > 1 {
				t.Fatalf("writes=%v, want write=%t", fake.writes, tc.write)
			}
			if tc.want == "" && !slices.Equal(fake.prefs["AdvertiseRoutes"].([]string), append(tc.routes, "0.0.0.0/0", "::/0")) {
				t.Fatalf("advertised routes: %v", fake.prefs["AdvertiseRoutes"])
			}
		})
	}
}

func TestRoutingGraphQLRead(t *testing.T) {
	query := `{tailscaleRouting{backendState advertiseExitNode subnetRoutes subnetDefaultsPending usingExitNode snatEnabled health lanInterface defaultSubnetRoutes lanWarning ipv4Forwarding ipv6Forwarding routeApprovalState routeApprovalMessage}}`
	fake := useFakeTailscale(t)
	fake.prefs["AdvertiseRoutes"] = []string{"192.168.42.0/24", "0.0.0.0/0", "::/0"}
	result := tailscaleGraphQL(t, 1, query, nil)
	for _, want := range []string{`"advertiseExitNode":true`, `"subnetRoutes":["192.168.42.0/24"]`, `"subnetDefaultsPending":false`, `"snatEnabled":true`,
		`"defaultSubnetRoutes":["192.168.42.0/24"]`, `"ipv4Forwarding":true`, `"health":[]`, `"routeApprovalState":"DISABLED"`} {
		if len(result["errors"]) != 0 || !strings.Contains(string(result["data"]), want) {
			t.Fatalf("missing %s: %s", want, result)
		}
	}
	fake.prefs["AdvertiseRoutes"] = nil
	if result = tailscaleGraphQL(t, 1, query, nil); !strings.Contains(string(result["data"]), `"subnetRoutes":[]`) {
		t.Fatalf("%s", result)
	}
	fake.fail["prefs"] = errors.New("secret prefs")
	result = tailscaleGraphQL(t, 1, query, nil)
	if !strings.Contains(string(result["errors"]), tailscale.ErrRoutingUnavailable.Error()) || strings.Contains(string(result["errors"]), "secret") {
		t.Fatalf("%s", result)
	}
}
