package tailscale

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

var (
	ErrUpdateUnavailable = errors.New("Unable to read the installed Tailscale version. Check that the tailscale command is installed and the portal can run it")
	ErrUpdateCheck       = errors.New("Unable to check for Tailscale updates. Check this device's internet access and try again")
	ErrUpdateVersion     = errors.New("This version is not the latest available update. Check for updates and install the version shown")
	ErrUpdateRunning     = errors.New("A Tailscale update is already running. Wait for it to finish")
	ErrUpdateStart       = errors.New("Unable to start the Tailscale update. Check that systemd is available and the portal runs as root")
)

// Client update states.
const (
	UpdateIdle      = "IDLE"
	UpdateRunning   = "UPDATING"
	UpdateSucceeded = "SUCCEEDED"
	UpdateFailed    = "FAILED"
)

// updateUnit is the transient systemd unit that runs "tailscale update". It is
// separate from the portal, so a portal restart cannot interrupt apt, and its
// state survives such a restart until the device reboots.
const (
	updateUnit         = "nanotail-tailscale-update.service"
	updateDescription  = "Tailscale update to "
	updateCheckTimeout = 30 * time.Second
)

var updateVersion = regexp.MustCompile(`^[0-9]{1,4}\.[0-9]{1,4}\.[0-9]{1,4}$`)

// ClientUpdate describes the installed Tailscale client, the latest known
// version and the state of the last update this portal started.
type ClientUpdate struct {
	CurrentVersion string
	// LatestVersion comes from the last check, or else from the control
	// server's client-version hint; empty if unknown.
	LatestVersion        string
	UpdateAvailable      bool
	UrgentSecurityUpdate bool
	// CheckedAt is the time of the last successful check, nil if none.
	CheckedAt  *time.Time
	AutoUpdate bool
	State      string
	// TargetVersion is the version the last update installs; empty if none.
	TargetVersion string
	StartedAt     *time.Time
	FinishedAt    *time.Time
}

// The last check's result, kept until the portal restarts.
var (
	gUpdateMu        sync.Mutex
	gUpdateLatest    string
	gUpdateCheckedAt *time.Time
)

// GetClientUpdate reads the installed version and update state without
// contacting the network.
func GetClientUpdate(ctx context.Context) (ClientUpdate, error) {
	ctx, cancel := context.WithTimeout(ctx, gTimeout)
	defer cancel()
	current, _, err := clientVersion(ctx, false)
	if err != nil {
		return ClientUpdate{}, ErrUpdateUnavailable
	}
	return describeUpdate(ctx, current), nil
}

// CheckClientUpdate asks Tailscale's package server for the latest version on
// the installed track and remembers it.
func CheckClientUpdate(ctx context.Context) (ClientUpdate, error) {
	ctx, cancel := context.WithTimeout(ctx, updateCheckTimeout)
	defer cancel()
	current, latest, err := clientVersion(ctx, true)
	if err != nil || latest == "" {
		return ClientUpdate{}, ErrUpdateCheck
	}
	now := time.Now().UTC()
	gUpdateMu.Lock()
	gUpdateLatest, gUpdateCheckedAt = latest, &now
	gUpdateMu.Unlock()
	return describeUpdate(ctx, current), nil
}

// StartClientUpdate starts "tailscale update" for version, which must be the
// latest known version and newer than the installed one. The update runs in its
// own systemd unit and restarts tailscaled, briefly interrupting the tailnet.
func StartClientUpdate(ctx context.Context, version string) (ClientUpdate, error) {
	if !updateVersion.MatchString(version) {
		return ClientUpdate{}, ErrUpdateVersion
	}
	ctx, cancel := context.WithTimeout(ctx, gTimeout)
	defer cancel()
	select {
	case gMutations <- struct{}{}:
		defer func() { <-gMutations }()
	case <-ctx.Done():
		return ClientUpdate{}, ErrUpdateUnavailable
	}
	current, _, err := clientVersion(ctx, false)
	if err != nil {
		return ClientUpdate{}, ErrUpdateUnavailable
	}
	latest, _ := latestVersion(ctx)
	if version != latest || !newerVersion(version, current) {
		return ClientUpdate{}, ErrUpdateVersion
	}
	if unit, err := readUpdateUnit(ctx); err == nil && unit.State == UpdateRunning {
		return ClientUpdate{}, ErrUpdateRunning
	}
	// Unload the previous run's unit so systemd-run can reuse its name. Both
	// fail harmlessly when no such unit is loaded.
	_, _ = gRunner.Run(ctx, "systemctl", "stop", updateUnit)
	_, _ = gRunner.Run(ctx, "systemctl", "reset-failed", updateUnit)
	args := []string{"--unit=" + updateUnit, "--description=" + updateDescription + version,
		"--property=RemainAfterExit=yes", "--quiet", "--", gBinary}
	if gSocket != "" {
		args = append(args, "--socket="+gSocket)
	}
	args = append(args, "update", "--yes", "--version="+version)
	if _, err := gRunner.Run(ctx, "systemd-run", args...); err != nil {
		return ClientUpdate{}, ErrUpdateStart
	}
	return describeUpdate(ctx, current), nil
}

// clientVersion returns the installed CLI version and, if upstream is set, the
// latest version on its track. The CLI and daemon come from one package.
func clientVersion(ctx context.Context, upstream bool) (string, string, error) {
	args := []string{"version", "--json"}
	if upstream {
		args = append(args, "--upstream")
	}
	data, err := run(ctx, args...)
	if err != nil {
		return "", "", err
	}
	var raw struct{ Short, Upstream string }
	if json.Unmarshal(data, &raw) != nil || !updateVersion.MatchString(raw.Short) ||
		(raw.Upstream != "" && !updateVersion.MatchString(raw.Upstream)) {
		return "", "", ErrInvalidOutput
	}
	return raw.Short, raw.Upstream, nil
}

// latestVersion prefers the last check over the control server's hint, and
// reports whether that hint flags an urgent security update.
func latestVersion(ctx context.Context) (string, bool) {
	gUpdateMu.Lock()
	latest := gUpdateLatest
	gUpdateMu.Unlock()
	urgent := false
	if status, err := GetStatus(ctx); err == nil && status.ClientVersion != nil && !status.ClientVersion.RunningLatest {
		urgent = status.ClientVersion.UrgentSecurityUpdate
		if latest == "" && updateVersion.MatchString(status.ClientVersion.LatestVersion) {
			latest = status.ClientVersion.LatestVersion
		}
	}
	return latest, urgent
}

// describeUpdate fills in everything but the installed version. Daemon reads
// are best effort: tailscaled restarts during an update.
func describeUpdate(ctx context.Context, current string) ClientUpdate {
	result := ClientUpdate{CurrentVersion: current, State: UpdateIdle}
	result.LatestVersion, result.UrgentSecurityUpdate = latestVersion(ctx)
	result.UpdateAvailable = newerVersion(result.LatestVersion, current)
	result.UrgentSecurityUpdate = result.UrgentSecurityUpdate && result.UpdateAvailable
	gUpdateMu.Lock()
	result.CheckedAt = gUpdateCheckedAt
	gUpdateMu.Unlock()
	if prefs, err := GetConfig(ctx); err == nil {
		result.AutoUpdate = prefs.AutoUpdate
	}
	if unit, err := readUpdateUnit(ctx); err == nil {
		result.State, result.TargetVersion, result.StartedAt, result.FinishedAt = unit.State, unit.Target, unit.StartedAt, unit.FinishedAt
	}
	return result
}

type updateUnitState struct {
	State, Target         string
	StartedAt, FinishedAt *time.Time
}

// readUpdateUnit maps the update unit's systemd state to a client update state.
func readUpdateUnit(ctx context.Context) (updateUnitState, error) {
	data, err := gRunner.Run(ctx, "systemctl", "show", updateUnit, "--timestamp=unix",
		"--property=LoadState,ActiveState,SubState,Result,Description,ExecMainStartTimestamp,ExecMainExitTimestamp")
	if err != nil {
		return updateUnitState{}, err
	}
	fields := map[string]string{}
	for line := range strings.SplitSeq(string(data), "\n") {
		if name, value, ok := strings.Cut(line, "="); ok {
			fields[name] = value
		}
	}
	unit := updateUnitState{State: UpdateIdle}
	if fields["LoadState"] != "loaded" {
		return unit, nil
	}
	switch active, sub := fields["ActiveState"], fields["SubState"]; {
	case active == "failed" || fields["Result"] != "success":
		unit.State = UpdateFailed
	case active == "active" && sub == "exited":
		unit.State = UpdateSucceeded
	case active == "activating" || active == "active" || active == "deactivating":
		unit.State = UpdateRunning
	default:
		return unit, nil // Stopped: nothing to report.
	}
	if target, ok := strings.CutPrefix(fields["Description"], updateDescription); ok && updateVersion.MatchString(target) {
		unit.Target = target
	}
	unit.StartedAt = unixTimestamp(fields["ExecMainStartTimestamp"])
	if unit.State != UpdateRunning {
		unit.FinishedAt = unixTimestamp(fields["ExecMainExitTimestamp"])
	}
	return unit, nil
}

// unixTimestamp parses systemctl's "@<seconds>" timestamps; empty is nil.
func unixTimestamp(value string) *time.Time {
	seconds, err := strconv.ParseInt(strings.TrimPrefix(value, "@"), 10, 64)
	if !strings.HasPrefix(value, "@") || err != nil || seconds <= 0 {
		return nil
	}
	t := time.Unix(seconds, 0).UTC()
	return &t
}

// newerVersion reports whether version a is newer than b. Invalid versions
// are never newer.
func newerVersion(a, b string) bool {
	if !updateVersion.MatchString(a) || !updateVersion.MatchString(b) {
		return false
	}
	pa, pb := strings.Split(a, "."), strings.Split(b, ".")
	for i := range pa {
		x, _ := strconv.Atoi(pa[i])
		y, _ := strconv.Atoi(pb[i])
		if x != y {
			return x > y
		}
	}
	return false
}
