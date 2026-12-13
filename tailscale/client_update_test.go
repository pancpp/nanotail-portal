package tailscale

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
)

// updateDaemon fakes the tailscale CLI and the systemctl/systemd-run commands
// a client update uses. unit is "systemctl show" output for the update unit.
type updateDaemon struct {
	t                *testing.T
	current, latest  string
	status, prefs    string
	unit             string
	startedUnit      string // unit after a successful systemd-run, if set
	versionErr       error
	upstreamErr      error
	startErr         error
	starts, upstream int
	started          []string
}

func newUpdateDaemon(t *testing.T) *updateDaemon {
	return &updateDaemon{t: t, current: "1.102.4", latest: "1.106.5",
		status: `{"BackendState":"Running"}`, prefs: `{"WantRunning":true,"AutoUpdate":{"Check":true,"Apply":true}}`,
		unit: "LoadState=not-found\nActiveState=inactive\nSubState=dead\nResult=success\n"}
}

func (d *updateDaemon) Run(_ context.Context, binary string, args ...string) ([]byte, error) {
	switch binary {
	case "systemctl":
		if args[0] == "show" {
			if args[1] != updateUnit {
				d.t.Fatalf("show %v", args)
			}
			return []byte(d.unit), nil
		}
		return nil, errors.New("unit not loaded")
	case "systemd-run":
		d.starts++
		d.started = args
		if d.startErr == nil && d.startedUnit != "" {
			d.unit = d.startedUnit
		}
		return nil, d.startErr
	case "/usr/bin/tailscale":
	default:
		d.t.Fatalf("unexpected command %s %v", binary, args)
	}
	if args[0] != "--socket=/run/test.sock" {
		d.t.Fatalf("missing socket: %v", args)
	}
	switch args = args[1:]; strings.Join(args, " ") {
	case "version --json":
		return []byte(`{"short":"` + d.current + `","long":"` + d.current + `-tabc"}`), d.versionErr
	case "version --json --upstream":
		d.upstream++
		if d.upstreamErr != nil {
			return nil, d.upstreamErr
		}
		return []byte(`{"short":"` + d.current + `","upstream":"` + d.latest + `"}`), nil
	case "status --json":
		return []byte(d.status), nil
	case "debug prefs":
		return []byte(d.prefs), nil
	}
	d.t.Fatalf("unexpected tailscale command %v", args)
	return nil, nil
}

func setupUpdate(t *testing.T) *updateDaemon {
	d := newUpdateDaemon(t)
	setup("/usr/bin/tailscale", "/run/test.sock", time.Second, d)
	return d
}

func TestClientUpdateCheckAndInstall(t *testing.T) {
	d := setupUpdate(t)
	update, err := GetClientUpdate(t.Context())
	if err != nil || update.CurrentVersion != "1.102.4" || update.LatestVersion != "" || update.UpdateAvailable ||
		update.CheckedAt != nil || !update.AutoUpdate || update.State != UpdateIdle || d.upstream != 0 {
		t.Fatalf("before check: %+v %v", update, err)
	}
	before := time.Now().Add(-time.Second)
	update, err = CheckClientUpdate(t.Context())
	if err != nil || update.LatestVersion != "1.106.5" || !update.UpdateAvailable || update.CheckedAt == nil || update.CheckedAt.Before(before) {
		t.Fatalf("check: %+v %v", update, err)
	}
	if update, _ = GetClientUpdate(t.Context()); update.LatestVersion != "1.106.5" || d.upstream != 1 {
		t.Fatalf("check result was not kept: %+v", update)
	}

	d.startedUnit = "LoadState=loaded\nActiveState=active\nSubState=running\nResult=success\nDescription=Tailscale update to 1.106.5\nExecMainStartTimestamp=@1797000000\nExecMainExitTimestamp=\n"
	update, err = StartClientUpdate(t.Context(), "1.106.5")
	if err != nil || update.State != UpdateRunning || update.TargetVersion != "1.106.5" || update.StartedAt == nil || update.FinishedAt != nil {
		t.Fatalf("start: %+v %v", update, err)
	}
	want := []string{"--unit=" + updateUnit, "--description=Tailscale update to 1.106.5", "--property=RemainAfterExit=yes", "--quiet", "--",
		"/usr/bin/tailscale", "--socket=/run/test.sock", "update", "--yes", "--version=1.106.5"}
	if !slices.Equal(d.started, want) {
		t.Fatalf("systemd-run %v, want %v", d.started, want)
	}
	if _, err := StartClientUpdate(t.Context(), "1.106.5"); !errors.Is(err, ErrUpdateRunning) || d.starts != 1 {
		t.Fatalf("second start: %v, starts=%d", err, d.starts)
	}
	if len(gMutations) != 0 {
		t.Fatal("start kept the mutation lock")
	}

	d.current = "1.106.5"
	d.unit = "LoadState=loaded\nActiveState=active\nSubState=exited\nResult=success\nDescription=Tailscale update to 1.106.5\nExecMainStartTimestamp=@1797000000\nExecMainExitTimestamp=@1797000040\n"
	update, err = GetClientUpdate(t.Context())
	if err != nil || update.State != UpdateSucceeded || update.CurrentVersion != "1.106.5" || update.UpdateAvailable ||
		update.FinishedAt == nil || update.FinishedAt.Sub(*update.StartedAt) != 40*time.Second {
		t.Fatalf("after update: %+v %v", update, err)
	}
}

func TestStartClientUpdateRejectsVersions(t *testing.T) {
	d := setupUpdate(t)
	if _, err := StartClientUpdate(t.Context(), "1.106.5"); !errors.Is(err, ErrUpdateVersion) {
		t.Fatalf("before any check: %v", err)
	}
	if _, err := CheckClientUpdate(t.Context()); err != nil {
		t.Fatal(err)
	}
	for _, version := range []string{"", "1.104.0", "1.102.4", "1.100.0", "--help", "1.106.5 --track=unstable", "v1.106.5", "1.106"} {
		if _, err := StartClientUpdate(t.Context(), version); !errors.Is(err, ErrUpdateVersion) {
			t.Fatalf("%q: %v", version, err)
		}
	}
	d.latest, d.current = "1.102.4", "1.102.4"
	if _, err := CheckClientUpdate(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, err := StartClientUpdate(t.Context(), "1.102.4"); !errors.Is(err, ErrUpdateVersion) {
		t.Fatalf("same version: %v", err)
	}
	if d.starts != 0 {
		t.Fatalf("rejected versions started %d updates", d.starts)
	}
}

func TestClientUpdateUsesControlHint(t *testing.T) {
	d := setupUpdate(t)
	d.status = `{"BackendState":"Running","ClientVersion":{"RunningLatest":false,"LatestVersion":"1.106.5","UrgentSecurityUpdate":true}}`
	update, err := GetClientUpdate(t.Context())
	if err != nil || update.LatestVersion != "1.106.5" || !update.UpdateAvailable || !update.UrgentSecurityUpdate || update.CheckedAt != nil {
		t.Fatalf("hint: %+v %v", update, err)
	}
	if _, err := StartClientUpdate(t.Context(), "1.106.5"); err != nil || d.starts != 1 {
		t.Fatalf("start from hint: %v", err)
	}
	// A hint is ignored once the client runs the latest version.
	d.status = `{"BackendState":"Running","ClientVersion":{"RunningLatest":true,"LatestVersion":"1.106.5","UrgentSecurityUpdate":true}}`
	if update, _ = GetClientUpdate(t.Context()); update.LatestVersion != "" || update.UrgentSecurityUpdate {
		t.Fatalf("running latest: %+v", update)
	}
}

func TestClientUpdateErrors(t *testing.T) {
	d := setupUpdate(t)
	d.versionErr = errors.New("private diagnostic")
	if _, err := GetClientUpdate(t.Context()); !errors.Is(err, ErrUpdateUnavailable) {
		t.Fatalf("version: %v", err)
	}
	d.versionErr = nil
	d.upstreamErr = errors.New("private diagnostic")
	if _, err := CheckClientUpdate(t.Context()); !errors.Is(err, ErrUpdateCheck) {
		t.Fatalf("upstream: %v", err)
	}
	d.upstreamErr = nil
	if _, err := CheckClientUpdate(t.Context()); err != nil {
		t.Fatal(err)
	}
	d.startErr = errors.New("private diagnostic")
	if _, err := StartClientUpdate(t.Context(), "1.106.5"); !errors.Is(err, ErrUpdateStart) {
		t.Fatalf("systemd-run: %v", err)
	}
	// The daemon may be down mid-update; the version and unit state still read.
	d.status, d.prefs = "not json", "not json"
	if update, err := GetClientUpdate(t.Context()); err != nil || update.CurrentVersion != "1.102.4" || update.AutoUpdate {
		t.Fatalf("daemon down: %+v %v", update, err)
	}
}

func TestUpdateUnitStates(t *testing.T) {
	for _, tc := range []struct{ unit, state, target string }{
		{"LoadState=not-found\nActiveState=inactive\nSubState=dead\nResult=success\n", UpdateIdle, ""},
		{"LoadState=loaded\nActiveState=inactive\nSubState=dead\nResult=success\nDescription=Tailscale update to 1.106.5\n", UpdateIdle, ""},
		{"LoadState=loaded\nActiveState=activating\nSubState=start\nResult=success\nDescription=Tailscale update to 1.106.5\n", UpdateRunning, "1.106.5"},
		{"LoadState=loaded\nActiveState=active\nSubState=running\nResult=success\nDescription=Tailscale update to 1.106.5\n", UpdateRunning, "1.106.5"},
		{"LoadState=loaded\nActiveState=active\nSubState=exited\nResult=success\nDescription=Tailscale update to 1.106.5\n", UpdateSucceeded, "1.106.5"},
		{"LoadState=loaded\nActiveState=failed\nSubState=failed\nResult=exit-code\nDescription=Tailscale update to 1.106.5\n", UpdateFailed, "1.106.5"},
		{"LoadState=loaded\nActiveState=failed\nSubState=failed\nResult=exit-code\nDescription=something else\n", UpdateFailed, ""},
	} {
		d := setupUpdate(t)
		d.unit = tc.unit
		update, err := GetClientUpdate(t.Context())
		if err != nil || update.State != tc.state || update.TargetVersion != tc.target {
			t.Fatalf("%q: %+v %v", tc.unit, update, err)
		}
	}
}

func TestConfigAutoUpdate(t *testing.T) {
	for value, want := range map[string]bool{`{"Apply":true}`: true, `{"Apply":"true"}`: true, `{"Apply":false}`: false, `{"Apply":null}`: false, `{}`: false, `null`: false} {
		setup("tailscale", "", time.Second, runnerFunc(func(context.Context, string, ...string) ([]byte, error) {
			return fmt.Appendf(nil, `{"WantRunning":true,"AutoUpdate":%s}`, value), nil
		}))
		if prefs, err := GetConfig(t.Context()); err != nil || prefs.AutoUpdate != want {
			t.Fatalf("%s: %+v %v", value, prefs, err)
		}
	}
}

func TestNewerVersion(t *testing.T) {
	for _, tc := range []struct {
		a, b string
		want bool
	}{
		{"1.106.5", "1.102.4", true}, {"1.102.10", "1.102.9", true}, {"2.0.0", "1.999.999", true},
		{"1.102.4", "1.102.4", false}, {"1.100.0", "1.102.4", false}, {"", "1.102.4", false}, {"1.106.5", "", false},
	} {
		if got := newerVersion(tc.a, tc.b); got != tc.want {
			t.Errorf("newerVersion(%q, %q) = %t", tc.a, tc.b, got)
		}
	}
}
