package factoryreset

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

func channelFixture(t *testing.T, raw, scale string) string {
	t.Helper()
	directory := t.TempDir()
	path := filepath.Join(directory, "in_voltage1_raw")
	if err := os.WriteFile(path, []byte(raw), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(directory, "in_voltage_scale"), []byte(scale), 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

func boardFiles(compatible string) func(string) ([]byte, error) {
	return func(path string) ([]byte, error) {
		if path == "/sys/firmware/devicetree/base/compatible" {
			return []byte(compatible), nil
		}
		if filepath.Base(path) == "in_voltage_scale" {
			return os.ReadFile(path)
		}
		return nil, os.ErrNotExist
	}
}

func TestFindRecoveryButton(t *testing.T) {
	channel := channelFixture(t, "1017\n", "1.757812500\n")
	glob := func(pattern string) ([]string, error) {
		if pattern != RECOVERY_CHANNEL_GLOB {
			t.Fatalf("glob pattern = %q", pattern)
		}
		return []string{channel}, nil
	}
	if _, err := findRecoveryButton(boardFiles("rockchip,rk3588\x00"), glob); err == nil {
		t.Fatal("unsupported board accepted")
	}
	if _, err := findRecoveryButton(boardFiles("friendlyelec,nanopi-zero2\x00rockchip,rk3528a\x00"), func(string) ([]string, error) { return nil, nil }); err == nil {
		t.Fatal("missing ADC channel accepted")
	}
	b, err := findRecoveryButton(boardFiles("friendlyelec,nanopi-zero2\x00rockchip,rk3528a\x00"), glob)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		raw     string
		pressed bool
	}{{"1017\n", false}, {"600\n", false}, {"10\n", true}, {"0\n", true}} {
		if err := os.WriteFile(channel, []byte(tc.raw), 0600); err != nil {
			t.Fatal(err)
		}
		if pressed, err := b.Pressed(); err != nil || pressed != tc.pressed {
			t.Errorf("raw %q: pressed = %v, %v; want %v", tc.raw, pressed, err, tc.pressed)
		}
	}
	if err := os.WriteFile(channel, []byte("busy"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Pressed(); err == nil {
		t.Fatal("invalid ADC reading accepted")
	}
}

type fakeButton struct {
	mu      sync.Mutex
	pressed bool
	err     error
}

func (b *fakeButton) set(pressed bool, err error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.pressed, b.err = pressed, err
}

func (b *fakeButton) Pressed() (bool, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.pressed, b.err
}

func TestWatchTriggersAfterContinuousHold(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		b := &fakeButton{}
		led := newFakeIndicator()
		var triggers atomic.Int32
		go watch(ctx, b, HOLD_DURATION, 100*time.Millisecond, func() { triggers.Add(1) }, led)
		wait := func(d time.Duration) { time.Sleep(d); synctest.Wait() }
		releases := func(want int) {
			t.Helper()
			if got := len(led.find("release")); got != want {
				t.Fatalf("LED released %d times, want %d", got, want)
			}
		}

		// A short press, a release, and a read error never trigger, and each
		// ends the blinking.
		b.set(true, nil)
		wait(5 * time.Second)
		b.set(false, nil)
		wait(time.Second)
		releases(1)
		b.set(true, nil)
		wait(5 * time.Second)
		b.set(true, errors.New("read failed"))
		wait(time.Second)
		releases(2)
		b.set(true, nil)
		blinks := len(led.find("blink"))
		wait(HOLD_DURATION - time.Second)
		if triggers.Load() != 0 {
			t.Fatalf("triggered %d times before a continuous %s hold", triggers.Load(), HOLD_DURATION)
		}
		hold := led.find("blink")[blinks:]
		if hold[0].elapsed != 0 || hold[len(hold)-1].elapsed < HOLD_DURATION-2*time.Second ||
			hold[len(hold)-1].elapsed >= HOLD_DURATION {
			t.Fatalf("blinks during the hold span %s to %s", hold[0].elapsed, hold[len(hold)-1].elapsed)
		}
		wait(2 * time.Second)
		if triggers.Load() != 1 {
			t.Fatalf("triggers = %d after a %s hold, want 1", triggers.Load(), HOLD_DURATION+time.Second)
		}
		releases(3) // the trigger returned, as a skipped reset does

		// Holding longer neither triggers again nor blinks; a new hold does.
		blinks = len(led.find("blink"))
		wait(30 * time.Second)
		if triggers.Load() != 1 || len(led.find("blink")) != blinks {
			t.Fatalf("held button triggered %d times and blinked %d times", triggers.Load(), len(led.find("blink"))-blinks)
		}
		b.set(false, nil)
		wait(time.Second)
		releases(3)
		b.set(true, nil)
		wait(HOLD_DURATION + time.Second)
		if triggers.Load() != 2 {
			t.Fatalf("triggers = %d after a second hold, want 2", triggers.Load())
		}
		releases(4)
	})
}
