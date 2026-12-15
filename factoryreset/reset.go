package factoryreset

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

// UPGRADE_LOCK and UPGRADE_PENDING mirror the upgrade package's state files.
const (
	UPGRADE_LOCK    = ".installation.lock"
	UPGRADE_PENDING = "pending.json"
)

type resetter struct {
	root        string
	logout      func(context.Context) error
	setHostname func(context.Context, string) error
	holdLED     func() (restore func() error, err error)
	ledDuration time.Duration
	exit        func(int)
}

// deployed reports whether executable is root/releases/<release>/nanotail-portal.
func (r *resetter) deployed(executable string) bool {
	release, ok := r.release(filepath.Dir(executable))
	return ok && executable == filepath.Join(r.root, "releases", release, "nanotail-portal")
}

// release returns the release name when path is a directory directly under
// root/releases.
func (r *resetter) release(path string) (string, bool) {
	releases := filepath.Join(r.root, "releases")
	name := filepath.Base(path)
	if filepath.Dir(path) != releases || name == "." || name == ".." || name == string(filepath.Separator) {
		return "", false
	}
	info, err := os.Lstat(path)
	return name, err == nil && info.IsDir()
}

func (r *resetter) linkedRelease(name string) (string, error) {
	target, err := filepath.EvalSymlinks(filepath.Join(r.root, name))
	if err != nil {
		return "", err
	}
	release, ok := r.release(target)
	if !ok {
		return "", fmt.Errorf("%s does not point to a release in %s", name, filepath.Join(r.root, "releases"))
	}
	return release, nil
}

// ensureFactoryRelease records the current release as the factory release
// when none is recorded and no upgrade is waiting for confirmation.
func (r *resetter) ensureFactoryRelease() error {
	if _, err := os.Lstat(filepath.Join(r.root, "factory")); err == nil {
		_, err := r.linkedRelease("factory")
		return err
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if _, err := os.Lstat(filepath.Join(r.root, "upgrade", UPGRADE_PENDING)); !errors.Is(err, os.ErrNotExist) {
		return errors.New("an upgrade is pending; recording the factory release later")
	}
	release, err := r.linkedRelease("current")
	if err != nil {
		return err
	}
	if err := r.replaceLink("factory", release); err != nil {
		return err
	}
	log.Printf("[factory-reset] recorded factory release %s", release)
	return nil
}

func (r *resetter) replaceLink(name, release string) error {
	temp := filepath.Join(r.root, "."+name+".tmp")
	_ = os.Remove(temp)
	if err := os.Symlink(filepath.Join("releases", release), temp); err != nil {
		return err
	}
	if err := os.Rename(temp, filepath.Join(r.root, name)); err != nil {
		_ = os.Remove(temp)
		return err
	}
	return syncDir(r.root)
}

// reset restores the factory deployment and exits so systemd restarts the
// factory release with default data. Each step leaves a bootable deployment.
func (r *resetter) reset() {
	log.Printf("[factory-reset] RECOVERY button held for %s; starting factory reset", HOLD_DURATION)
	lock, err := r.lockUpgrades()
	if err != nil {
		log.Printf("[factory-reset] skipped: %v", err)
		return
	}
	if lock != nil {
		defer lock.Close()
	}
	waitLED := r.lightLED()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	err = r.logout(ctx)
	cancel()
	if err != nil {
		log.Printf("[factory-reset] Tailscale logout failed; continuing: %v", err)
	}
	ctx, cancel = context.WithTimeout(context.Background(), 30*time.Second)
	err = r.setHostname(ctx, FACTORY_HOSTNAME)
	cancel()
	if err != nil {
		log.Printf("[factory-reset] hostname reset to %s failed; continuing: %v", FACTORY_HOSTNAME, err)
	}
	if err := r.restoreFactoryRelease(); err != nil {
		log.Printf("[factory-reset] keeping the current release: %v", err)
	}
	if err := clearDir(filepath.Join(r.root, "upgrade"), UPGRADE_LOCK); err != nil {
		log.Printf("[factory-reset] clear upgrade state: %v", err)
	}
	log.Print("[factory-reset] clearing portal data; exiting for restart")
	if err := clearDir(filepath.Join(r.root, "data")); err != nil {
		log.Printf("[factory-reset] clear portal data: %v", err)
	}
	waitLED()
	r.exit(0)
}

// lightLED turns LED1 on solid for ledDuration while the reset runs, then
// restores it. The returned wait blocks until the LED is restored, so the exit
// never cuts the signal short or leaves the LED lit after the restart.
func (r *resetter) lightLED() (wait func()) {
	restore, err := r.holdLED()
	if err != nil {
		log.Printf("[factory-reset] LED1 not lit; continuing: %v", err)
		return func() {}
	}
	done := make(chan struct{})
	time.AfterFunc(r.ledDuration, func() {
		defer close(done)
		if err := restore(); err != nil {
			log.Printf("[factory-reset] restore LED1: %v", err)
		}
	})
	return func() { <-done }
}

// lockUpgrades holds the upgrade installation lock so no upgrade can start or
// activate during the reset. It refuses while an upgrade transaction is open.
func (r *resetter) lockUpgrades() (*os.File, error) {
	directory := filepath.Join(r.root, "upgrade")
	lock, err := os.OpenFile(filepath.Join(directory, UPGRADE_LOCK), os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW, 0600)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		lock.Close()
		return nil, errors.New("an upgrade is in progress")
	}
	if _, err := os.Lstat(filepath.Join(directory, UPGRADE_PENDING)); !errors.Is(err, os.ErrNotExist) {
		lock.Close()
		return nil, errors.New("an upgrade is waiting for confirmation")
	}
	return lock, nil
}

// restoreFactoryRelease points current at the factory release, then removes
// previous and every other release.
func (r *resetter) restoreFactoryRelease() error {
	release, err := r.linkedRelease("factory")
	if err != nil {
		return err
	}
	info, err := os.Stat(filepath.Join(r.root, "releases", release, "nanotail-portal"))
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Mode()&0111 == 0 {
		return fmt.Errorf("factory release %s has no executable portal", release)
	}
	if err := r.replaceLink("current", release); err != nil {
		return err
	}
	log.Printf("[factory-reset] restored factory release %s", release)
	if err := os.Remove(filepath.Join(r.root, "previous")); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	releases := filepath.Join(r.root, "releases")
	entries, err := os.ReadDir(releases)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if entry.Name() == release {
			continue
		}
		if err := os.RemoveAll(filepath.Join(releases, entry.Name())); err != nil {
			return err
		}
	}
	return syncDir(releases)
}

// clearDir removes the contents of directory except keep, preserving the
// directory itself: systemd uses data/ as the service working directory.
func clearDir(directory string, keep ...string) error {
	entries, err := os.ReadDir(directory)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var failed []string
	for _, entry := range entries {
		if contains(keep, entry.Name()) {
			continue
		}
		if err := os.RemoveAll(filepath.Join(directory, entry.Name())); err != nil {
			failed = append(failed, err.Error())
		}
	}
	if err := syncDir(directory); err != nil {
		failed = append(failed, err.Error())
	}
	if len(failed) > 0 {
		return errors.New(strings.Join(failed, "; "))
	}
	return nil
}

func contains(values []string, value string) bool {
	for _, v := range values {
		if v == value {
			return true
		}
	}
	return false
}

func syncDir(directory string) error {
	dir, err := os.Open(directory)
	if err != nil {
		return err
	}
	defer dir.Close()
	return dir.Sync()
}
