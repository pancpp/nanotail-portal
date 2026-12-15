// Package factoryreset restores the deployed portal to its factory state when
// the board's RECOVERY button is held down.
package factoryreset

import (
	"context"
	"log"
	"os"
	"path/filepath"
	"time"

	"github.com/pancpp/nanotail-portal/device"
	"github.com/pancpp/nanotail-portal/tailscale"
)

const (
	DEPLOY_DIR       = "/srv/nanotail-portal"
	FACTORY_HOSTNAME = "nanotail"
	HOLD_DURATION    = 10 * time.Second
	LED_DURATION     = 5 * time.Second
	BLINK_INTERVAL   = 500 * time.Millisecond
	POLL_INTERVAL    = 100 * time.Millisecond
)

// Init starts monitoring the RECOVERY button until ctx is canceled. It records
// the factory release on first use. Hosts without the button, and portals not
// running from DEPLOY_DIR, log why the reset is unavailable and continue.
func Init(ctx context.Context) {
	led := &resetLED{take: takeLED}
	r := &resetter{
		root:        DEPLOY_DIR,
		logout:      logoutTailscale,
		setHostname: device.NewConfigurator().SetHostname,
		led:         led,
		ledDuration: LED_DURATION,
		exit:        os.Exit,
	}
	executable, err := os.Executable()
	if err == nil {
		executable, err = filepath.EvalSymlinks(executable)
	}
	if err != nil || !r.deployed(executable) {
		log.Printf("[factory-reset] disabled: portal is not running from %s", r.root)
		return
	}
	if err := r.ensureFactoryRelease(); err != nil {
		log.Printf("[factory-reset] factory release not recorded: %v", err)
	}
	button, err := openRecoveryButton()
	if err != nil {
		log.Printf("[factory-reset] disabled: %v", err)
		return
	}
	go watch(ctx, button, HOLD_DURATION, POLL_INTERVAL, r.reset, led)
}

func logoutTailscale(ctx context.Context) error {
	return tailscale.Logout(ctx)
}
