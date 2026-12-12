package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"os/signal"
	"runtime"
	"syscall"
	"time"

	"github.com/pancpp/nanotail-portal/app"
	"github.com/pancpp/nanotail-portal/conf"
	"github.com/pancpp/nanotail-portal/database"
	"github.com/pancpp/nanotail-portal/logger"
	"github.com/pancpp/nanotail-portal/migrations"
	"github.com/pancpp/nanotail-portal/upgrade"
)

func main() {
	if err := run(); err != nil {
		log.Print(err)
		os.Exit(1)
	}
}

func run() error {
	ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT, syscall.SIGHUP)
	defer cancel()
	if conf.UpgradeRecovery() {
		return upgrade.RunRecovery(ctx)
	}
	if err := conf.PrepareDataDir(); err != nil {
		return err
	}
	// config
	if err := conf.Init(); err != nil {
		return err
	}

	// logger
	if err := logger.Init(); err != nil {
		return err
	}
	defer logger.Close()

	log.Println("Hello, nanotail portal!")

	executable, err := os.Executable()
	if err != nil {
		return err
	}
	keys, err := upgrade.TrustedKeys()
	if err != nil {
		return err
	}
	installer := upgrade.NewInstaller(upgrade.InstallerOptions{
		Executable: executable,
	}, keys, runtime.GOOS, runtime.GOARCH)
	if err := installer.BeforeStartup(ctx); err != nil {
		return fmt.Errorf("upgrade startup recovery: %w", err)
	}
	if ctx.Err() != nil {
		return nil
	}

	if err := database.Init(ctx); err != nil {
		return err
	}
	defer database.Close()
	if err := migrations.Init(ctx); err != nil {
		return err
	}
	if err := app.Init(ctx); err != nil {
		return err
	}
	runtime, err := app.Start(ctx, installer)
	if err != nil {
		return err
	}
	readyErr := installer.MarkReady(ctx)
	if readyErr != nil {
		shutdownCtx, stop := context.WithTimeout(context.Background(), 30*time.Second)
		_ = runtime.Shutdown(shutdownCtx)
		stop()
		return fmt.Errorf("confirm upgraded portal startup: %w", readyErr)
	}
	installRequested := false
	select {
	case <-ctx.Done():
	case err = <-runtime.Errors():
	case <-installer.Requests():
		installRequested = true
		log.Print("[upgrade] draining portal requests and workers before activation")
	}
	shutdownCtx, stop := context.WithTimeout(context.Background(), 30*time.Second)
	shutdownErr := runtime.Shutdown(shutdownCtx)
	stop()
	if shutdownErr != nil {
		// Keep a prepared journal armed: the independent monitor can restart
		// the old release even if a stuck worker also prevents process exit.
		return fmt.Errorf("stop portal before shutdown: %w", shutdownErr)
	}
	if installRequested {
		if err := database.Close(); err != nil {
			_ = installer.Abort(context.Background())
			return fmt.Errorf("close database before upgrade: %w", err)
		}
		activateCtx, activateCancel := context.WithTimeout(context.Background(), 2*time.Minute)
		err := installer.Activate(activateCtx)
		activateCancel()
		if err != nil {
			return fmt.Errorf("activate upgrade; independent recovery will restore the prior release: %w", err)
		}
		log.Print("[upgrade] release activated; exiting for systemd restart")
		return nil
	}
	_ = installer.Abort(context.Background())
	return err
}
