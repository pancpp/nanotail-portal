package app

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/pancpp/nanotail-portal/app/graph"
	"github.com/pancpp/nanotail-portal/auth"
	"github.com/pancpp/nanotail-portal/tailscale"
)

const renewalFields = `{ state authURL canRenew attemptID }`

// renewalOperations returns the four renewal operations for attempt id.
func renewalOperations(id string) map[string]string {
	return map[string]string{
		"tailscaleKeyRenewal":           `query { tailscaleKeyRenewal ` + renewalFields + ` }`,
		"renewTailscaleNodeKey":         `mutation { renewTailscaleNodeKey ` + renewalFields + ` }`,
		"beginTailscaleNodeKeyRenewal":  `mutation { beginTailscaleNodeKeyRenewal(attemptID:"` + id + `") ` + renewalFields + ` }`,
		"cancelTailscaleNodeKeyRenewal": `mutation { cancelTailscaleNodeKeyRenewal(attemptID:"` + id + `") ` + renewalFields + ` }`,
	}
}

// renewal runs one renewal operation and decodes its result, or returns the
// single error message.
func renewal(t *testing.T, pid int64, field, id string) (tailscale.KeyRenewal, string) {
	t.Helper()
	result := tailscaleGraphQL(t, pid, renewalOperations(id)[field], nil)
	if len(result["errors"]) != 0 {
		var errs []struct{ Message string }
		if err := json.Unmarshal(result["errors"], &errs); err != nil || len(errs) != 1 || string(result["data"]) != "null" {
			t.Fatalf("result=%s", result)
		}
		return tailscale.KeyRenewal{}, errs[0].Message
	}
	var data map[string]tailscale.KeyRenewal
	if err := json.Unmarshal(result["data"], &data); err != nil {
		t.Fatal(err)
	}
	return data[field], ""
}

func TestNodeKeyRenewalRequiresAdministrator(t *testing.T) {
	_, regular := setupTailscaleUsers(t)
	fake := useFakeTailscale(t)
	for field := range renewalOperations("attempt-1") {
		for _, tc := range []struct {
			pid  int64
			want string
		}{{regular.PID, graph.ErrKeyRenewalAdmin.Error()}, {0, auth.ErrUnauthorized.Error()}, {99999, auth.ErrUnauthorized.Error()}} {
			if _, message := renewal(t, tc.pid, field, "attempt-1"); message != tc.want {
				t.Fatalf("%s as %d: %q, want %q", field, tc.pid, message, tc.want)
			}
		}
	}
	if len(fake.commands) != 0 {
		t.Fatalf("unauthorized renewal reached tailscale: %v", fake.commands)
	}
}

func TestNodeKeyRenewalGraphQL(t *testing.T) {
	admin, _ := setupTailscaleUsers(t)
	const link = "https://login.tailscale.com/a/test"
	login := []string{"debug", "localapi", "POST", "/localapi/v0/login-interactive"}

	fake := useFakeTailscale(t)
	if value, message := renewal(t, admin.PID, "tailscaleKeyRenewal", ""); message != "" || value != (tailscale.KeyRenewal{State: "IDLE", CanRenew: true}) {
		t.Fatalf("idle: %+v %q", value, message)
	}
	prepared, message := renewal(t, admin.PID, "renewTailscaleNodeKey", "")
	if message != "" || prepared.State != "READY" || prepared.AttemptID == "" || len(fake.writes) != 0 {
		t.Fatalf("prepare: %+v %q writes=%v", prepared, message, fake.writes)
	}
	if _, message := renewal(t, admin.PID, "beginTailscaleNodeKeyRenewal", "stale"); message != tailscale.ErrKeyRenewalChanged.Error() {
		t.Fatalf("stale attempt: %q", message)
	}
	if value, message := renewal(t, admin.PID, "beginTailscaleNodeKeyRenewal", prepared.AttemptID); message != "" || value.State != "STARTING" ||
		!slices.EqualFunc(fake.writes, [][]string{login}, slices.Equal) {
		t.Fatalf("begin: %+v %q writes=%v", value, message, fake.writes)
	}
	fake.status["AuthURL"] = link
	if value, message := renewal(t, admin.PID, "tailscaleKeyRenewal", ""); message != "" || value.State != "AWAITING_LOGIN" || value.AuthURL != link {
		t.Fatalf("awaiting login: %+v %q", value, message)
	}
	if _, message := renewal(t, admin.PID, "cancelTailscaleNodeKeyRenewal", prepared.AttemptID); message != tailscale.ErrKeyRenewalStarted.Error() {
		t.Fatalf("cancel after start: %q", message)
	}

	fake = useFakeTailscale(t)
	prepared, _ = renewal(t, admin.PID, "renewTailscaleNodeKey", "")
	if value, message := renewal(t, admin.PID, "cancelTailscaleNodeKeyRenewal", prepared.AttemptID); message != "" || value.State != "CANCELLED" || len(fake.writes) != 0 {
		t.Fatalf("cancel: %+v %q writes=%v", value, message, fake.writes)
	}
}

func TestNodeKeyRenewalErrors(t *testing.T) {
	admin, _ := setupTailscaleUsers(t)
	for _, tc := range []struct {
		name, field string
		setup       func(*fakeTailscale)
		want        error
	}{
		{"status unavailable", "tailscaleKeyRenewal", func(f *fakeTailscale) { f.fail["status"] = errors.New("private daemon output") }, tailscale.ErrKeyRenewalUnavailable},
		{"unsafe sign-in URL", "tailscaleKeyRenewal", func(f *fakeTailscale) { f.status["AuthURL"] = "https://attacker.invalid/a/test" }, tailscale.ErrKeyRenewalURL},
		{"key expiry disabled", "renewTailscaleNodeKey", func(f *fakeTailscale) {
			f.status["Self"] = map[string]any{"ID": "nSelf", "PublicKey": "nodekey:current"}
		}, tailscale.ErrKeyRenewalDisabled},
		{"not ready for sign-in", "renewTailscaleNodeKey", func(f *fakeTailscale) { f.status = map[string]any{"BackendState": "NoState"} }, tailscale.ErrKeyRenewalUnconfigured},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fake := useFakeTailscale(t)
			tc.setup(fake)
			result := tailscaleGraphQL(t, admin.PID, renewalOperations("")[tc.field], nil)
			requireGraphQLResult(t, result, "", tc.want.Error())
			if strings.Contains(string(result["errors"]), "attacker") || strings.Contains(string(result["errors"]), "private") {
				t.Fatalf("leaked daemon detail: %s", result)
			}
		})
	}
	fake := useFakeTailscale(t)
	fake.fail["login"] = errors.New("private daemon output")
	prepared, _ := renewal(t, admin.PID, "renewTailscaleNodeKey", "")
	if _, message := renewal(t, admin.PID, "beginTailscaleNodeKeyRenewal", prepared.AttemptID); message != tailscale.ErrKeyRenewalStart.Error() {
		t.Fatalf("failed start: %q", message)
	}
}

func TestGeneralStatusProtectsRenewalURL(t *testing.T) {
	admin, regular := setupTailscaleUsers(t)
	const link = "https://login.tailscale.com/a/test"
	fake := useFakeTailscale(t)
	fake.status = map[string]any{"BackendState": "NeedsLogin", "AuthURL": link}
	r := &graph.Resolver{}
	for _, pid := range []int64{admin.PID, regular.PID, 99999, 0} {
		ctx := context.WithValue(t.Context(), graph.QUERY_CONTEXT_KEY, &graph.ContextValue{UserPID: pid})
		status, err := r.Query().TailscaleStatus(ctx)
		want := ""
		if pid == admin.PID {
			want = link
		}
		if err != nil || status.AuthURL != want {
			t.Fatalf("pid=%d status=%+v err=%v", pid, status, err)
		}
	}
}
