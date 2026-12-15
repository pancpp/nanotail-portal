package factoryreset

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"testing/synctest"
	"time"
)

type deployFixture struct {
	root      string
	logouts   int
	hostnames []string
	exits     []int
	ledOn     int
	ledOff    int
	ledErr    error
	r         *resetter
}

// newDeployFixture builds root/releases/{v1,v2,v3} with current -> v3,
// previous -> v2, and optionally factory -> v1, plus data and upgrade state.
func newDeployFixture(t *testing.T, factory bool, logoutErr error) *deployFixture {
	return newDeployFixtureWithHostnameErr(t, factory, logoutErr, nil)
}

func newDeployFixtureWithHostnameErr(t *testing.T, factory bool, logoutErr, hostnameErr error) *deployFixture {
	t.Helper()
	f := &deployFixture{root: t.TempDir()}
	for _, release := range []string{"v1", "v2", "v3"} {
		write(t, filepath.Join(f.root, "releases", release, "nanotail-portal"), 0755)
	}
	link(t, f.root, "current", "v3")
	link(t, f.root, "previous", "v2")
	if factory {
		link(t, f.root, "factory", "v1")
	}
	for _, name := range []string{".nanotail-portal.lock", "nanotail-portal.yml", "nanotail-portal.sqlite3", "nanotail-portal.sqlite3-wal", "nanotail-portal.key", "logs/nanotail-portal.log"} {
		write(t, filepath.Join(f.root, "data", name), 0600)
	}
	for _, name := range []string{UPGRADE_LOCK, "last-installation.json", "staging/package.tar.gz"} {
		write(t, filepath.Join(f.root, "upgrade", name), 0600)
	}
	f.r = &resetter{
		root:   f.root,
		logout: func(context.Context) error { f.logouts++; return logoutErr },
		setHostname: func(_ context.Context, hostname string) error {
			f.hostnames = append(f.hostnames, hostname)
			return hostnameErr
		},
		holdLED: func() (func() error, error) {
			if f.ledErr != nil {
				return nil, f.ledErr
			}
			f.ledOn++
			return func() error { f.ledOff++; return nil }, nil
		},
		exit: func(code int) { f.exits = append(f.exits, code) },
	}
	return f
}

func write(t *testing.T, path string, mode os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("x"), mode); err != nil {
		t.Fatal(err)
	}
}

func link(t *testing.T, root, name, release string) {
	t.Helper()
	if err := os.Symlink(filepath.Join("releases", release), filepath.Join(root, name)); err != nil {
		t.Fatal(err)
	}
}

func (f *deployFixture) target(t *testing.T, name string) string {
	t.Helper()
	target, err := os.Readlink(filepath.Join(f.root, name))
	if err != nil {
		t.Fatal(err)
	}
	return target
}

func (f *deployFixture) entries(t *testing.T, directory string) []string {
	t.Helper()
	entries, err := os.ReadDir(filepath.Join(f.root, directory))
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	return names
}

func (f *deployFixture) requireUnchanged(t *testing.T) {
	t.Helper()
	if f.logouts != 0 || len(f.hostnames) != 0 || len(f.exits) != 0 || f.ledOn != 0 {
		t.Fatalf("skipped reset logged out %d times, set hostnames %v, exited %v and lit the LED %d times",
			f.logouts, f.hostnames, f.exits, f.ledOn)
	}
	if got := f.target(t, "current"); got != "releases/v3" {
		t.Fatalf("current = %s", got)
	}
	if got := f.entries(t, "data"); len(got) != 6 {
		t.Fatalf("data changed: %v", got)
	}
}

func TestDeployed(t *testing.T) {
	f := newDeployFixture(t, true, nil)
	for executable, want := range map[string]bool{
		filepath.Join(f.root, "releases", "v3", "nanotail-portal"):         true,
		filepath.Join(f.root, "releases", "v3", "other"):                   false,
		filepath.Join(f.root, "releases", "missing", "nanotail-portal"):    false,
		filepath.Join(f.root, "releases", "nanotail-portal"):               false,
		filepath.Join(t.TempDir(), "releases", "v3", "nanotail-portal"):    false,
		filepath.Join(f.root, "data", "releases", "v3", "nanotail-portal"): false,
	} {
		if got := f.r.deployed(executable); got != want {
			t.Errorf("deployed(%s) = %v, want %v", executable, got, want)
		}
	}
}

func TestEnsureFactoryRelease(t *testing.T) {
	f := newDeployFixture(t, false, nil)
	write(t, filepath.Join(f.root, "upgrade", UPGRADE_PENDING), 0600)
	if err := f.r.ensureFactoryRelease(); err == nil {
		t.Fatal("factory release recorded while an upgrade is pending")
	}
	if _, err := os.Lstat(filepath.Join(f.root, "factory")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("factory link created during pending upgrade: %v", err)
	}
	if err := os.Remove(filepath.Join(f.root, "upgrade", UPGRADE_PENDING)); err != nil {
		t.Fatal(err)
	}
	if err := f.r.ensureFactoryRelease(); err != nil {
		t.Fatal(err)
	}
	if got := f.target(t, "factory"); got != "releases/v3" {
		t.Fatalf("factory = %s, want releases/v3", got)
	}
	// An existing factory release is kept after upgrades change current.
	if err := os.Remove(filepath.Join(f.root, "current")); err != nil {
		t.Fatal(err)
	}
	link(t, f.root, "current", "v2")
	if err := f.r.ensureFactoryRelease(); err != nil {
		t.Fatal(err)
	}
	if got := f.target(t, "factory"); got != "releases/v3" {
		t.Fatalf("factory changed to %s", got)
	}
	if err := os.Remove(filepath.Join(f.root, "factory")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../elsewhere", filepath.Join(f.root, "factory")); err != nil {
		t.Fatal(err)
	}
	if err := f.r.ensureFactoryRelease(); err == nil {
		t.Fatal("invalid factory link accepted")
	}
}

func TestResetRestoresFactoryDeployment(t *testing.T) {
	f := newDeployFixture(t, true, nil)
	f.r.reset()
	if f.logouts != 1 || len(f.exits) != 1 || f.exits[0] != 0 {
		t.Fatalf("logouts = %d, exits = %v", f.logouts, f.exits)
	}
	if len(f.hostnames) != 1 || f.hostnames[0] != FACTORY_HOSTNAME {
		t.Fatalf("hostnames = %v, want [%s]", f.hostnames, FACTORY_HOSTNAME)
	}
	if f.ledOn != 1 || f.ledOff != 1 {
		t.Fatalf("LED lit %d times and restored %d times, want 1 and 1", f.ledOn, f.ledOff)
	}
	if got := f.target(t, "current"); got != "releases/v1" {
		t.Fatalf("current = %s, want releases/v1", got)
	}
	if got := f.target(t, "factory"); got != "releases/v1" {
		t.Fatalf("factory = %s", got)
	}
	if _, err := os.Lstat(filepath.Join(f.root, "previous")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("previous kept: %v", err)
	}
	if got := f.entries(t, "releases"); len(got) != 1 || got[0] != "v1" {
		t.Fatalf("releases = %v, want [v1]", got)
	}
	if got := f.entries(t, "data"); len(got) != 0 {
		t.Fatalf("data not cleared: %v", got)
	}
	if got := f.entries(t, "upgrade"); len(got) != 1 || got[0] != UPGRADE_LOCK {
		t.Fatalf("upgrade state = %v, want only the lock", got)
	}
}

func TestResetContinuesWhenLogoutFails(t *testing.T) {
	f := newDeployFixture(t, true, errors.New("tailscaled unavailable"))
	f.r.reset()
	if len(f.exits) != 1 || f.target(t, "current") != "releases/v1" || len(f.entries(t, "data")) != 0 {
		t.Fatalf("reset stopped after logout failure: exits %v", f.exits)
	}
}

func TestResetContinuesWhenHostnameResetFails(t *testing.T) {
	f := newDeployFixtureWithHostnameErr(t, true, nil, errors.New("nmcli unavailable"))
	f.r.reset()
	if len(f.exits) != 1 || f.target(t, "current") != "releases/v1" || len(f.entries(t, "data")) != 0 {
		t.Fatalf("reset stopped after hostname failure: exits %v", f.exits)
	}
}

// The LED stays on for LED_DURATION from the start of the reset: a fast reset
// waits for it before exiting, and a slow one turns it off on time.
func TestResetLightsLEDForLEDDuration(t *testing.T) {
	for _, logoutTime := range []time.Duration{0, 2 * LED_DURATION} {
		synctest.Test(t, func(t *testing.T) {
			f := newDeployFixture(t, true, nil)
			start := time.Now()
			var lit, restored, exited []time.Duration
			f.r.ledDuration = LED_DURATION
			f.r.logout = func(context.Context) error { time.Sleep(logoutTime); return nil }
			f.r.holdLED = func() (func() error, error) {
				lit = append(lit, time.Since(start))
				return func() error { restored = append(restored, time.Since(start)); return nil }, nil
			}
			f.r.exit = func(int) { exited = append(exited, time.Since(start)) }
			f.r.reset()
			wantExit := max(LED_DURATION, logoutTime)
			if len(lit) != 1 || lit[0] != 0 || len(restored) != 1 || restored[0] != LED_DURATION ||
				len(exited) != 1 || exited[0] != wantExit {
				t.Fatalf("logout taking %s: LED lit at %v, restored at %v, exited at %v; want 0, %s, %s",
					logoutTime, lit, restored, exited, LED_DURATION, wantExit)
			}
		})
	}
}

func TestResetContinuesWhenLEDFails(t *testing.T) {
	f := newDeployFixture(t, true, nil)
	f.ledErr = errors.New("LED busy")
	f.r.reset()
	if len(f.exits) != 1 || f.target(t, "current") != "releases/v1" || len(f.entries(t, "data")) != 0 {
		t.Fatalf("reset stopped after LED failure: exits %v", f.exits)
	}
}

func TestResetWithoutFactoryReleaseKeepsCurrentRelease(t *testing.T) {
	f := newDeployFixture(t, false, nil)
	f.r.reset()
	if got := f.target(t, "current"); got != "releases/v3" {
		t.Fatalf("current = %s, want releases/v3", got)
	}
	if got := f.entries(t, "releases"); len(got) != 3 {
		t.Fatalf("releases removed without a factory release: %v", got)
	}
	if len(f.entries(t, "data")) != 0 || len(f.exits) != 1 {
		t.Fatalf("data not cleared or no exit: exits %v", f.exits)
	}
}

func TestResetSkipsDuringUpgrade(t *testing.T) {
	f := newDeployFixture(t, true, nil)
	lock, err := os.OpenFile(filepath.Join(f.root, "upgrade", UPGRADE_LOCK), os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		t.Fatal(err)
	}
	f.r.reset()
	lock.Close()
	f.requireUnchanged(t)

	write(t, filepath.Join(f.root, "upgrade", UPGRADE_PENDING), 0600)
	f.r.reset()
	f.requireUnchanged(t)
}
