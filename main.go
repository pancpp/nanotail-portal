package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/pancpp/nanotail-portal/app"
	"github.com/pancpp/nanotail-portal/conf"
	"github.com/pancpp/nanotail-portal/database"
	"github.com/pancpp/nanotail-portal/factoryreset"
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

	// Upgrading recovery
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

	// upgrader
	if err := upgrade.Init(ctx); err != nil {
		return err
	}
	if ctx.Err() != nil {
		return nil
	}

	// Init database
	if err := database.Init(ctx); err != nil {
		return err
	}
	defer database.Close()
	if err := migrations.Init(ctx); err != nil {
		return err
	}

	// Init app
	if err := app.Init(ctx); err != nil {
		return err
	}
	// RECOVERY button monitor. A reset logs out through package tailscale,
	// which app.Init configures.
	factoryreset.Init(ctx)
	readyErr := upgrade.MarkReady(ctx)
	if readyErr != nil {
		shutdownCtx, stop := context.WithTimeout(context.Background(), 30*time.Second)
		_ = app.Shutdown(shutdownCtx)
		stop()
		return readyErr
	}
	var err error
	installRequested := false
	select {
	case <-ctx.Done():
	case err = <-app.Errors():
	case <-upgrade.Requested():
		installRequested = true
		log.Print("[upgrade] draining portal requests and workers before activation")
	}
	shutdownCtx, stop := context.WithTimeout(context.Background(), 30*time.Second)
	shutdownErr := app.Shutdown(shutdownCtx)
	stop()
	if shutdownErr != nil {
		// Keep a prepared journal armed: the independent monitor can restart
		// the old release even if a stuck worker also prevents process exit.
		return fmt.Errorf("stop portal before shutdown: %w", shutdownErr)
	}
	if installRequested {
		return upgrade.Install(database.Close)
	}
	upgrade.Abort()
	return err
}
