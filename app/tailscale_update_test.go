package app

import (
	"encoding/json"
	"errors"
	"testing"

	"github.com/pancpp/nanotail-portal/app/graph"
	"github.com/pancpp/nanotail-portal/auth"
	"github.com/pancpp/nanotail-portal/tailscale"
)

const clientUpdateFields = `{ currentVersion latestVersion updateAvailable urgentSecurityUpdate checkedAt autoUpdate state targetVersion startedAt finishedAt }`

type clientUpdateResult struct {
	CurrentVersion       string
	LatestVersion        *string
	UpdateAvailable      bool
	UrgentSecurityUpdate bool
	CheckedAt            *string
	State                string
	TargetVersion        *string
}

// clientUpdate runs one update operation and decodes its result, or returns
// the single error message.
func clientUpdate(t *testing.T, pid int64, field, query string) (clientUpdateResult, string) {
	t.Helper()
	result := tailscaleGraphQL(t, pid, query, nil)
	if len(result["errors"]) != 0 {
		var errs []struct{ Message string }
		if err := json.Unmarshal(result["errors"], &errs); err != nil || len(errs) != 1 || string(result["data"]) != "null" {
			t.Fatalf("result=%s", result)
		}
		return clientUpdateResult{}, errs[0].Message
	}
	var data map[string]clientUpdateResult
	if err := json.Unmarshal(result["data"], &data); err != nil {
		t.Fatal(err)
	}
	return data[field], ""
}

var (
	readUpdate  = `query { tailscaleClientUpdate ` + clientUpdateFields + ` }`
	checkUpdate = `mutation { checkTailscaleUpdate ` + clientUpdateFields + ` }`
)

func startUpdate(version string) string {
	return `mutation { updateTailscale(version: "` + version + `") ` + clientUpdateFields + ` }`
}

func TestTailscaleClientUpdateGraphQL(t *testing.T) {
	admin, regular := setupTailscaleUsers(t)
	fake := useFakeTailscale(t)
	// Every signed-in user can read the version; nothing contacts the network.
	update, message := clientUpdate(t, regular.PID, "tailscaleClientUpdate", readUpdate)
	if message != "" || update.CurrentVersion != "1.102.4" || update.LatestVersion != nil || update.UpdateAvailable || update.State != "IDLE" {
		t.Fatalf("read: %+v %q", update, message)
	}
	update, message = clientUpdate(t, admin.PID, "checkTailscaleUpdate", checkUpdate)
	if message != "" || update.LatestVersion == nil || *update.LatestVersion != "1.106.5" || !update.UpdateAvailable || update.CheckedAt == nil {
		t.Fatalf("check: %+v %q", update, message)
	}
	if _, message = clientUpdate(t, admin.PID, "updateTailscale", startUpdate("1.104.0")); message != tailscale.ErrUpdateVersion.Error() {
		t.Fatalf("stale version: %q", message)
	}
	update, message = clientUpdate(t, admin.PID, "updateTailscale", startUpdate("1.106.5"))
	if message != "" || update.State != "UPDATING" || update.TargetVersion == nil || *update.TargetVersion != "1.106.5" || len(fake.writes) != 1 {
		t.Fatalf("start: %+v %q writes=%v", update, message, fake.writes)
	}
	if _, message = clientUpdate(t, admin.PID, "updateTailscale", startUpdate("1.106.5")); message != tailscale.ErrUpdateRunning.Error() || len(fake.writes) != 1 {
		t.Fatalf("second start: %q writes=%v", message, fake.writes)
	}
}

func TestTailscaleUpdateRequiresAdministrator(t *testing.T) {
	_, regular := setupTailscaleUsers(t)
	fake := useFakeTailscale(t)
	for _, operation := range []struct{ field, query string }{{"checkTailscaleUpdate", checkUpdate}, {"updateTailscale", startUpdate("1.106.5")}} {
		for _, tc := range []struct {
			pid  int64
			want string
		}{{regular.PID, graph.ErrTailscaleUpdateAdmin.Error()}, {0, auth.ErrUnauthorized.Error()}, {99999, auth.ErrUnauthorized.Error()}} {
			if _, message := clientUpdate(t, tc.pid, operation.field, operation.query); message != tc.want {
				t.Fatalf("%s as %d: %q, want %q", operation.field, tc.pid, message, tc.want)
			}
		}
	}
	if len(fake.commands) != 0 {
		t.Fatalf("unauthorized update reached tailscale: %v", fake.commands)
	}
}

func TestTailscaleUpdateErrorsAreReadable(t *testing.T) {
	admin, _ := setupTailscaleUsers(t)
	fake := useFakeTailscale(t)
	fake.fail["version"] = errors.New("private diagnostic")
	requireGraphQLResult(t, tailscaleGraphQL(t, admin.PID, readUpdate, nil), "", tailscale.ErrUpdateUnavailable.Error())
	requireGraphQLResult(t, tailscaleGraphQL(t, admin.PID, checkUpdate, nil), "", tailscale.ErrUpdateCheck.Error())
	delete(fake.fail, "version")
	if _, message := clientUpdate(t, admin.PID, "checkTailscaleUpdate", checkUpdate); message != "" {
		t.Fatal(message)
	}
	fake.fail["systemd-run"] = errors.New("private diagnostic")
	requireGraphQLResult(t, tailscaleGraphQL(t, admin.PID, startUpdate("1.106.5"), nil), "", tailscale.ErrUpdateStart.Error())
}
