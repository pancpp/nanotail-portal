package app

import (
	"errors"
	"slices"
	"testing"

	"github.com/pancpp/nanotail-portal/app/graph"
	"github.com/pancpp/nanotail-portal/auth"
	"github.com/pancpp/nanotail-portal/tailscale"
)

func TestLogoutTailscaleGraphQL(t *testing.T) {
	admin, regular := setupTailscaleUsers(t)
	for _, tc := range []struct {
		name  string
		pid   int64
		fail  error
		want  string
		write bool
	}{
		{name: "admin", pid: admin.PID, write: true},
		{name: "regular", pid: regular.PID, want: graph.ErrConnectionAdmin.Error()},
		{name: "missing identity", want: auth.ErrUnauthorized.Error()},
		{name: "deleted identity", pid: 99999, want: auth.ErrUnauthorized.Error()},
		{name: "unknown outcome", pid: admin.PID, fail: errors.New("private daemon output"), want: tailscale.ErrLogoutApply.Error(), write: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fake := useFakeTailscale(t)
			fake.fail["logout"] = tc.fail
			result := tailscaleGraphQL(t, tc.pid, `mutation { logoutTailscale }`, nil)
			requireGraphQLResult(t, result, `{"logoutTailscale":true}`, tc.want)
			if tc.write != slices.EqualFunc(fake.writes, [][]string{{"logout"}}, slices.Equal) || !tc.write && len(fake.commands) != 0 {
				t.Fatalf("commands=%v, want logout=%t", fake.commands, tc.write)
			}
		})
	}
}
