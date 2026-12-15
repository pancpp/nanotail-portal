package activityled

import (
	"errors"
	"sync"
)

// owner arbitrates the traffic LED between the traffic monitor and an Override.
var owner struct {
	sync.Mutex
	monitor LED  // the running traffic monitor's LED, if any
	wanted  bool // the monitor's last write, replayed when an Override is released
	held    bool // an Override has the LED; the monitor's writes are ignored
}

// Override is exclusive use of the traffic LED for a signal of its own.
type Override struct {
	led  LED // nil on a board without the LED
	done bool
}

// TakeOver takes the traffic LED from the traffic monitor, which stops
// writing it until Release. When the monitor is not running, TakeOver opens
// the LED itself. On a board without the LED the Override does nothing.
func TakeOver() (*Override, error) {
	return takeOver(func() (LED, error) {
		platform, err := Detect()
		if err != nil {
			return nil, err
		}
		return platform.OpenTrafficLED()
	})
}

func takeOver(open func() (LED, error)) (*Override, error) {
	owner.Lock()
	defer owner.Unlock()
	if owner.held {
		return nil, errors.New("traffic LED is already taken over")
	}
	led := owner.monitor
	if led == nil {
		var err error
		if led, err = open(); err != nil || led == nil {
			return &Override{}, err
		}
	}
	owner.held = true
	return &Override{led: led}, nil
}

// Set turns the LED on or off.
func (o *Override) Set(on bool) error {
	owner.Lock()
	defer owner.Unlock()
	if o.led == nil || o.done {
		return nil
	}
	return o.led.Set(on)
}

// Release returns the LED to the traffic monitor in the state the monitor
// last set, or restores it when the monitor is not running.
func (o *Override) Release() error {
	owner.Lock()
	defer owner.Unlock()
	if o.led == nil || o.done {
		return nil
	}
	o.done, owner.held = true, false
	if owner.monitor == o.led {
		return o.led.Set(owner.wanted)
	}
	return o.led.Close()
}

// Restore returns the LED to the state it had before the portal took it over,
// for a process about to exit. The traffic monitor never writes it again.
func (o *Override) Restore() error {
	owner.Lock()
	defer owner.Unlock()
	if o.led == nil || o.done {
		return nil
	}
	o.done = true
	return o.led.Close()
}

// openShared opens the monitor's LED. While an Override that opened the LED
// itself holds it, the monitor does not start: that happens only when the
// RECOVERY button is held while the portal starts.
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
	owner.monitor, owner.wanted = led, false
	return sharedLED{led}, nil
}

// sharedLED is the monitor's view of its LED: while an Override holds it,
// writes are only recorded and Close is left to the Override.
type sharedLED struct{ led LED }

func (l sharedLED) Set(on bool) error {
	owner.Lock()
	defer owner.Unlock()
	owner.wanted = on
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
