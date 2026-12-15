package factoryreset

import (
	"log"
	"time"

	"github.com/pancpp/nanotail-portal/activityled"
)

// indicator is LED1 as the RECOVERY hold and the reset use it.
type indicator interface {
	Blink(elapsed time.Duration) // the button has been held for elapsed
	Solid()                      // the reset is running
	Release()                    // the hold ended without a reset
	Restore()                    // the portal is about to exit
}

type ledOverride interface {
	Set(on bool) error
	Release() error
	Restore() error
}

// resetLED takes LED1 from the traffic monitor while RECOVERY is held. It
// blinks, on and off for BLINK_INTERVAL each, until the reset starts and the
// LED stays on. A failure is logged once per hold and never stops a reset.
type resetLED struct {
	take   func() (ledOverride, error)
	led    ledOverride
	on     bool // the last write, valid while led is set
	failed bool
}

func takeLED() (ledOverride, error) {
	led, err := activityled.TakeOver()
	if err != nil {
		return nil, err
	}
	return led, nil
}

func (l *resetLED) Blink(elapsed time.Duration) {
	l.set(elapsed/BLINK_INTERVAL%2 == 0)
}

func (l *resetLED) Solid() { l.set(true) }

func (l *resetLED) set(on bool) {
	if l.failed {
		return
	}
	if l.led == nil {
		led, err := l.take()
		if err != nil {
			log.Printf("[factory-reset] LED1 unavailable; continuing without it: %v", err)
			l.failed = true
			return
		}
		l.led, l.on = led, !on
	}
	if l.on == on {
		return
	}
	if err := l.led.Set(on); err != nil {
		log.Printf("[factory-reset] set LED1; continuing without it: %v", err)
		l.failed = true
		return
	}
	l.on = on
}

func (l *resetLED) Release() {
	if l.led != nil {
		if err := l.led.Release(); err != nil {
			log.Printf("[factory-reset] return LED1 to the traffic monitor: %v", err)
		}
	}
	l.led, l.failed = nil, false
}

func (l *resetLED) Restore() {
	if l.led != nil {
		if err := l.led.Restore(); err != nil {
			log.Printf("[factory-reset] restore LED1: %v", err)
		}
	}
	l.led, l.failed = nil, false
}
