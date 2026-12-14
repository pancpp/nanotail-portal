package upgrade

import (
	"context"
	"fmt"
	"log"
	"os"
	"runtime"
	"time"

	"github.com/pancpp/nanotail-portal/conf"
)

// The portal's upgrade lifecycle. main calls these in order:
//
//	Init → (database, app start) → MarkReady → wait for Requested()
//	→ stop the app → Install, or Abort when exiting for another reason.
var (
	gInstaller *Installer
	gService   *Service
)

// Init loads the trusted release keys, finishes or rolls back an interrupted
// installation, and loads any previously staged package. Call it once after
// configuration and logging, before the database opens. Without a usable key
// file the portal still starts, but no upgrade package can be verified.
func Init(ctx context.Context) error {
	keys, err := TrustedKeys()
	if err != nil {
		log.Printf("(upgrade) package verification is unavailable: %v", err)
		keys = nil
	}
	executable, err := os.Executable()
	if err != nil {
		return err
	}
	installer := NewInstaller(InstallerOptions{Executable: executable}, keys, runtime.GOOS, runtime.GOARCH)
	if err := installer.BeforeStartup(ctx); err != nil {
		return fmt.Errorf("upgrade startup recovery: %w", err)
	}
	version, _, _, _ := conf.GetVersion()
	service := NewService(STAGING_DIR, version, runtime.GOOS, runtime.GOARCH, keys, NewGitHubSource())
	service.SetInstaller(installer)
	if err := service.Load(ctx); err != nil {
		log.Printf("(upgrade) previous staged package is unavailable: %v", err)
	}
	gInstaller, gService = installer, service
	return nil
}

// Default returns the service the WebUI uses to check, download and install
// upgrades, or nil before Init.
func Default() *Service { return gService }

// MarkReady confirms a newly installed release once the portal is serving.
// If it fails, the caller must exit so recovery restores the previous release.
func MarkReady(ctx context.Context) error {
	if gInstaller == nil {
		return nil
	}
	if err := gInstaller.MarkReady(ctx); err != nil {
		return fmt.Errorf("confirm upgraded portal startup: %w", err)
	}
	return nil
}

// Requested receives once an accepted installation is waiting for the portal
// to stop serving. It never receives before Init.
func Requested() <-chan struct{} {
	if gInstaller == nil {
		return nil
	}
	return gInstaller.Requests()
}

// Install activates the accepted release after the caller has stopped the
// portal's HTTP server and workers. closeDatabase runs first so SQLite is
// closed before the release links change. On success the caller exits and
// systemd starts the new release.
func Install(closeDatabase func() error) error {
	if gInstaller == nil {
		return ErrInstallUnsupported
	}
	if err := closeDatabase(); err != nil {
		_ = gInstaller.Abort(context.Background())
		return fmt.Errorf("close database before upgrade: %w", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	if err := gInstaller.Activate(ctx); err != nil {
		return fmt.Errorf("activate upgrade; independent recovery will restore the prior release: %w", err)
	}
	log.Print("[upgrade] release activated; exiting for systemd restart")
	return nil
}

// Abort discards an accepted installation that will not be activated because
// the portal is exiting for another reason.
func Abort() {
	if gInstaller != nil {
		_ = gInstaller.Abort(context.Background())
	}
}
