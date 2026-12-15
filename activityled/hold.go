package activityled

import (
	"errors"
	"sync"
)

// owner arbitrates the traffic LED between the traffic monitor and HoldOn.
var owner struct {
	sync.Mutex
	monitor LED  // the running traffic monitor's LED, if any
	held    bool // HoldOn has the LED; the monitor no longer writes it
}

// HoldOn turns the traffic LED on solid for the rest of the process, taking it
// from the traffic monitor or opening it when the monitor is not running.
// restore returns the LED to the state it had before the portal took it over;
// call it just before the process exits. Boards without the LED get a no-op.
func HoldOn() (restore func() error, err error) {
	return holdOn(func() (LED, error) {
		platform, err := Detect()
		if err != nil {
			return nil, err
		}
		return platform.OpenTrafficLED()
	})
}

func holdOn(open func() (LED, error)) (func() error, error) {
	owner.Lock()
	defer owner.Unlock()
	if owner.held {
		return nil, errors.New("traffic LED is already held on")
	}
	led, opened := owner.monitor, false
	if led == nil {
		var err error
		if led, err = open(); err != nil {
			return nil, err
		}
		if led == nil {
			owner.held = true
			return func() error { return nil }, nil
		}
		opened = true
	}
	if err := led.Set(true); err != nil {
		if opened {
			err = errors.Join(err, led.Close())
		}
		return nil, err
	}
	owner.held = true
	return func() error {
		owner.Lock()
		defer owner.Unlock()
		return led.Close()
	}, nil
}

// openShared opens the monitor's LED unless HoldOn already has it.
func openShared(platform Platform) (LED, error) {
	owner.Lock()
	defer owner.Unlock()
	if owner.held {
		return nil, nil
	}
	led, err := platform.OpenTrafficLED()
	if err != nil || led == nil {
		return nil, err
	}
	owner.monitor = led
	return sharedLED{led}, nil
}

// sharedLED is the monitor's view of its LED: once HoldOn has it, writes and
// Close are ignored, and HoldOn's restore closes the LED instead.
type sharedLED struct{ led LED }

func (l sharedLED) Set(on bool) error {
	owner.Lock()
	defer owner.Unlock()
	if owner.held {
		return nil
	}
	return l.led.Set(on)
}

func (l sharedLED) Close() error {
	owner.Lock()
	defer owner.Unlock()
	if owner.monitor == l.led {
		owner.monitor = nil
	}
	if owner.held {
		return nil
	}
	return l.led.Close()
}
