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

func TestHoldOnTakesLEDFromMonitor(t *testing.T) {
	resetOwner(t)
	synctest.Test(t, func(t *testing.T) {
		led := &fakeLED{}
		var rx atomic.Uint64
		source := samplerFunc(func(context.Context) (trafficSample, error) {
			return sampleAt(time.Now(), rx.Add(64*1024), 0), nil
		})
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan error, 1)
		go func() { done <- runPlatform(ctx, &fakePlatform{led: led}, source) }()
		time.Sleep(2 * time.Second)
		synctest.Wait()
		if led.pulses() == 0 {
			t.Fatal("monitor did not blink before the hold")
		}

		restore, err := holdOn(func() (LED, error) { t.Fatal("opened a second LED"); return nil, nil })
		if err != nil || !led.on() {
			t.Fatalf("holdOn = %v, LED on = %v", err, led.on())
		}
		held, _ := led.state()
		time.Sleep(2 * time.Second)
		synctest.Wait()
		if writes, _ := led.state(); writes != held || !led.on() {
			t.Fatalf("monitor wrote the held LED: %d writes after the hold", writes-held)
		}

		cancel()
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		if _, closed := led.state(); closed != 0 || !led.on() {
			t.Fatalf("stopped monitor released the held LED: closed %d, on %v", closed, led.on())
		}
		if err := restore(); err != nil {
			t.Fatal(err)
		}
		if _, closed := led.state(); closed != 1 {
			t.Fatalf("restore closed the LED %d times, want 1", closed)
		}
	})
}

func TestHoldOnOpensLEDWithoutMonitor(t *testing.T) {
	resetOwner(t)
	led := &fakeLED{}
	restore, err := holdOn(func() (LED, error) { return led, nil })
	if err != nil || !led.on() {
		t.Fatalf("holdOn = %v, LED on = %v", err, led.on())
	}
	if _, err := holdOn(func() (LED, error) { return &fakeLED{}, nil }); err == nil {
		t.Fatal("second holdOn succeeded")
	}
	platform := &fakePlatform{led: &fakeLED{}}
	source := samplerFunc(func(context.Context) (sample trafficSample, err error) {
		t.Fatal("monitor polled traffic while the LED was held")
		return
	})
	if err := runPlatform(t.Context(), platform, source); err != nil || platform.opens != 0 {
		t.Fatalf("monitor after hold = %v, opened the LED %d times", err, platform.opens)
	}
	if err := restore(); err != nil {
		t.Fatal(err)
	}
	if _, closed := led.state(); closed != 1 {
		t.Fatalf("restore closed the LED %d times, want 1", closed)
	}
}

func TestHoldOnFailures(t *testing.T) {
	t.Run("set fails", func(t *testing.T) {
		resetOwner(t)
		led := &fakeLED{setErr: errors.New("write failed")}
		if _, err := holdOn(func() (LED, error) { return led, nil }); err == nil {
			t.Fatal("holdOn ignored a failed write")
		}
		if _, closed := led.state(); closed != 1 {
			t.Fatalf("failed hold closed the LED %d times, want 1", closed)
		}
		if _, err := holdOn(func() (LED, error) { return &fakeLED{}, nil }); err != nil {
			t.Fatalf("hold after a failed hold: %v", err)
		}
	})
	t.Run("open fails", func(t *testing.T) {
		resetOwner(t)
		if _, err := holdOn(func() (LED, error) { return nil, errors.New("permission denied") }); err == nil {
			t.Fatal("holdOn ignored a failed open")
		}
	})
	t.Run("no LED", func(t *testing.T) {
		resetOwner(t)
		restore, err := holdOn(func() (LED, error) { return nil, nil })
		if err != nil || restore() != nil {
			t.Fatalf("holdOn without an LED = %v", err)
		}
	})
}
