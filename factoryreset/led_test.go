package factoryreset

import (
	"errors"
	"slices"
	"sync"
	"testing"
	"time"
)

type ledEvent struct {
	name    string
	at      time.Duration // since the indicator was created
	elapsed time.Duration // Blink's argument
}

// fakeIndicator records how the hold and the reset drive LED1.
type fakeIndicator struct {
	mu     sync.Mutex
	start  time.Time
	events []ledEvent
}

func newFakeIndicator() *fakeIndicator { return &fakeIndicator{start: time.Now()} }

func (f *fakeIndicator) add(name string, elapsed time.Duration) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.events = append(f.events, ledEvent{name, time.Since(f.start), elapsed})
}

func (f *fakeIndicator) Blink(elapsed time.Duration) { f.add("blink", elapsed) }
func (f *fakeIndicator) Solid()                      { f.add("solid", 0) }
func (f *fakeIndicator) Release()                    { f.add("release", 0) }
func (f *fakeIndicator) Restore()                    { f.add("restore", 0) }

func (f *fakeIndicator) find(name string) []ledEvent {
	f.mu.Lock()
	defer f.mu.Unlock()
	var found []ledEvent
	for _, event := range f.events {
		if event.name == name {
			found = append(found, event)
		}
	}
	return found
}

type fakeOverride struct {
	writes             []bool
	releases, restores int
	setErr             error
}

func (o *fakeOverride) Set(on bool) error {
	if o.setErr != nil {
		return o.setErr
	}
	o.writes = append(o.writes, on)
	return nil
}
func (o *fakeOverride) Release() error { o.releases++; return nil }
func (o *fakeOverride) Restore() error { o.restores++; return nil }

func newResetLED(takeErr error) (*resetLED, *fakeOverride, *int) {
	override, takes := &fakeOverride{}, new(int)
	led := &resetLED{take: func() (ledOverride, error) {
		*takes++
		if takeErr != nil {
			return nil, takeErr
		}
		return override, nil
	}}
	return led, override, takes
}

func TestResetLEDBlinksThenStaysOn(t *testing.T) {
	led, override, takes := newResetLED(nil)
	const i = BLINK_INTERVAL
	for _, elapsed := range []time.Duration{0, i / 2, i - 1, i, 2*i - 1, 2 * i, 3 * i, 4*i + i/2} {
		led.Blink(elapsed)
	}
	led.Solid()
	led.Solid()
	if want := []bool{true, false, true, false, true}; !slices.Equal(override.writes, want) || *takes != 1 {
		t.Fatalf("writes = %v, takes = %d; want %v and 1", override.writes, *takes, want)
	}
	led.Restore()
	if override.restores != 1 || override.releases != 0 {
		t.Fatalf("restores = %d, releases = %d", override.restores, override.releases)
	}
	// A later hold takes the LED again.
	led.Blink(0)
	led.Release()
	led.Release()
	if *takes != 2 || override.releases != 1 || !slices.Equal(override.writes[5:], []bool{true}) {
		t.Fatalf("second hold: takes %d, releases %d, writes %v", *takes, override.releases, override.writes)
	}
}

func TestResetLEDFailures(t *testing.T) {
	t.Run("take fails", func(t *testing.T) {
		led, _, takes := newResetLED(errors.New("permission denied"))
		led.Blink(0)
		led.Blink(time.Second)
		led.Solid()
		led.Restore()
		if *takes != 1 {
			t.Fatalf("takes = %d during one hold, want 1", *takes)
		}
		led.Blink(0)
		if *takes != 2 {
			t.Fatalf("takes = %d after a new hold, want 2", *takes)
		}
	})
	t.Run("set fails", func(t *testing.T) {
		led, override, _ := newResetLED(nil)
		override.setErr = errors.New("write failed")
		led.Blink(0)
		override.setErr = nil
		led.Blink(time.Second)
		led.Solid()
		if len(override.writes) != 0 {
			t.Fatalf("wrote %v after a failed write", override.writes)
		}
		led.Release()
		if override.releases != 1 {
			t.Fatalf("failed LED not returned to the traffic monitor: releases %d", override.releases)
		}
	})
}
