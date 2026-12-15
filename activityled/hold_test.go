package activityled

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

type fakePlatform struct {
	led   LED
	opens int
}

func (*fakePlatform) Name() string { return "fake" }
func (p *fakePlatform) OpenTrafficLED() (LED, error) {
	p.opens++
	return p.led, nil
}

func resetOwner(t *testing.T) {
	t.Helper()
	clear := func() {
		owner.Lock()
		defer owner.Unlock()
		owner.monitor, owner.held = nil, false
	}
	clear()
	t.Cleanup(clear)
}

func (l *fakeLED) state() (writes, closed int) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.writes), l.closed
}

func (l *fakeLED) last() (on bool, writes int) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.writes) > 0 {
		on = l.writes[len(l.writes)-1]
	}
	return on, len(l.writes)
}

// startMonitor runs the traffic monitor on led until the test ends; traffic
// reports whether the VPN is busy.
func startMonitor(t *testing.T, led *fakeLED, traffic *atomic.Bool) func() {
	var rx atomic.Uint64
	source := samplerFunc(func(context.Context) (trafficSample, error) {
		if traffic.Load() {
			rx.Add(64 * 1024)
		}
		return sampleAt(time.Now(), rx.Load(), 0), nil
	})
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- runPlatform(ctx, &fakePlatform{led: led}, source) }()
	return func() {
		cancel()
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
}

func TestTakeOverAndReleaseToMonitor(t *testing.T) {
	resetOwner(t)
	synctest.Test(t, func(t *testing.T) {
		led := &fakeLED{}
		var traffic atomic.Bool
		stop := startMonitor(t, led, &traffic)
		time.Sleep(time.Second)
		synctest.Wait()

		o, err := takeOver(func() (LED, error) { t.Fatal("opened a second LED"); return nil, nil })
		if err != nil {
			t.Fatal(err)
		}
		if _, err := takeOver(func() (LED, error) { return &fakeLED{}, nil }); err == nil {
			t.Fatal("second takeOver succeeded")
		}
		if err := o.Set(true); err != nil {
			t.Fatal(err)
		}
		// Traffic starts while the LED is held: the monitor must not write it.
		traffic.Store(true)
		_, held := led.last()
		time.Sleep(2 * time.Second)
		synctest.Wait()
		if on, writes := led.last(); writes != held || !on {
			t.Fatalf("monitor wrote the held LED: %d writes, on %v", writes-held, on)
		}

		// Released while idle, the LED goes off and the monitor drives it again.
		traffic.Store(false)
		time.Sleep(2 * time.Second)
		synctest.Wait()
		if err := o.Release(); err != nil {
			t.Fatal(err)
		}
		if on, _ := led.last(); on {
			t.Fatal("released LED left on while the VPN is idle")
		}
		traffic.Store(true)
		before := led.pulses()
		time.Sleep(2 * time.Second)
		synctest.Wait()
		if led.pulses() == before {
			t.Fatal("monitor did not resume after the release")
		}
		if err := o.Set(true); err != nil {
			t.Fatal(err)
		}
		stop()
		if _, closed := led.state(); closed != 1 {
			t.Fatalf("monitor closed the LED %d times, want 1", closed)
		}
	})
}

func TestTakeOverRestoreBeforeExit(t *testing.T) {
	resetOwner(t)
	synctest.Test(t, func(t *testing.T) {
		led := &fakeLED{}
		var traffic atomic.Bool
		traffic.Store(true)
		stop := startMonitor(t, led, &traffic)
		time.Sleep(time.Second)
		synctest.Wait()

		o, err := takeOver(nil)
		if err != nil {
			t.Fatal(err)
		}
		if err := o.Restore(); err != nil {
			t.Fatal(err)
		}
		restored, _ := led.state()
		time.Sleep(2 * time.Second)
		synctest.Wait()
		if writes, closed := led.state(); writes != restored || closed != 1 {
			t.Fatalf("after restore: %d more writes, closed %d times", writes-restored, closed)
		}
		stop()
		if _, closed := led.state(); closed != 1 {
			t.Fatalf("stopped monitor closed the restored LED again: %d", closed)
		}
	})
}

func TestTakeOverOpensLEDWithoutMonitor(t *testing.T) {
	resetOwner(t)
	led := &fakeLED{}
	o, err := takeOver(func() (LED, error) { return led, nil })
	if err != nil || o.Set(true) != nil || !led.on() {
		t.Fatalf("takeOver = %v, LED on = %v", err, led.on())
	}
	platform := &fakePlatform{led: &fakeLED{}}
	source := samplerFunc(func(context.Context) (sample trafficSample, err error) {
		t.Fatal("monitor polled traffic while the LED was held")
		return
	})
	if err := runPlatform(t.Context(), platform, source); err != nil || platform.opens != 0 {
		t.Fatalf("monitor during takeover = %v, opened the LED %d times", err, platform.opens)
	}
	if err := o.Release(); err != nil {
		t.Fatal(err)
	}
	if _, closed := led.state(); closed != 1 {
		t.Fatalf("release closed the LED %d times, want 1", closed)
	}
	if err := o.Set(true); err != nil || o.Release() != nil || o.Restore() != nil {
		t.Fatal("released override still acted")
	}
	if _, closed := led.state(); closed != 1 {
		t.Fatalf("released override closed the LED again: %d", closed)
	}
	if _, err := takeOver(func() (LED, error) { return &fakeLED{}, nil }); err != nil {
		t.Fatalf("takeOver after release: %v", err)
	}
}

func TestTakeOverFailures(t *testing.T) {
	t.Run("open fails", func(t *testing.T) {
		resetOwner(t)
		if _, err := takeOver(func() (LED, error) { return nil, errors.New("permission denied") }); err == nil {
			t.Fatal("takeOver ignored a failed open")
		}
		if _, err := takeOver(func() (LED, error) { return &fakeLED{}, nil }); err != nil {
			t.Fatalf("takeOver after a failed open: %v", err)
		}
	})
	t.Run("no LED", func(t *testing.T) {
		resetOwner(t)
		o, err := takeOver(func() (LED, error) { return nil, nil })
		if err != nil || o.Set(true) != nil || o.Release() != nil || o.Restore() != nil {
			t.Fatalf("takeOver without an LED = %v", err)
		}
	})
}
