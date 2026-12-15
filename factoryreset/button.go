package factoryreset

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const (
	BOARD_COMPATIBLE = "friendlyelec,nanopi-zero2"
	// The NanoPi Zero2 schematic wires K2_RCRY (RECOVERY) to SARADC_IN1_RECOVER.
	// Kernels disagree on its key code, so read the channel voltage directly.
	RECOVERY_CHANNEL_GLOB = "/sys/bus/platform/devices/ffae0000.*/iio:device*/in_voltage1_raw"
	// The input idles near 1.8 V and a press pulls it to ground.
	PRESSED_MILLIVOLTS = 900
)

type button interface {
	Pressed() (bool, error)
}

type adcButton struct {
	raw   string
	scale float64 // millivolts per raw unit
}

func openRecoveryButton() (button, error) {
	return findRecoveryButton(os.ReadFile, filepath.Glob)
}

func findRecoveryButton(readFile func(string) ([]byte, error), glob func(string) ([]string, error)) (button, error) {
	supported := false
	for _, path := range []string{"/sys/firmware/devicetree/base/compatible", "/proc/device-tree/compatible"} {
		data, err := readFile(path)
		if err != nil {
			continue
		}
		for _, compatible := range bytes.Split(data, []byte{0}) {
			if string(compatible) == BOARD_COMPATIBLE {
				supported = true
			}
		}
		break
	}
	if !supported {
		return nil, errors.New("board has no supported RECOVERY button")
	}
	channels, err := glob(RECOVERY_CHANNEL_GLOB)
	if err != nil || len(channels) != 1 {
		return nil, errors.New("RECOVERY button ADC channel not found")
	}
	data, err := readFile(filepath.Join(filepath.Dir(channels[0]), "in_voltage_scale"))
	if err != nil {
		return nil, fmt.Errorf("read RECOVERY button ADC scale: %w", err)
	}
	scale, err := strconv.ParseFloat(strings.TrimSpace(string(data)), 64)
	if err != nil || scale <= 0 {
		return nil, errors.New("invalid RECOVERY button ADC scale")
	}
	return &adcButton{raw: channels[0], scale: scale}, nil
}

func (b *adcButton) Pressed() (bool, error) {
	data, err := os.ReadFile(b.raw)
	if err != nil {
		return false, err
	}
	raw, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil {
		return false, fmt.Errorf("invalid ADC reading %q", strings.TrimSpace(string(data)))
	}
	return float64(raw)*b.scale < PRESSED_MILLIVOLTS, nil
}

// watch calls trigger once the button has been pressed continuously for hold,
// blinking led during the hold. A trigger that returns (reset skipped) needs a
// release and a new hold.
func watch(ctx context.Context, b button, hold, interval time.Duration, trigger func(), led indicator) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	defer led.Release()
	var since time.Time
	fired, failing := false, false
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		pressed, err := b.Pressed()
		if err != nil {
			if !failing {
				log.Printf("[factory-reset] read RECOVERY button: %v", err)
			}
			failing = true
			pressed = false
		} else {
			failing = false
		}
		if !pressed {
			if !since.IsZero() && !fired {
				led.Release()
			}
			since, fired = time.Time{}, false
			continue
		}
		if fired {
			continue
		}
		if since.IsZero() {
			since = time.Now()
			log.Printf("[factory-reset] RECOVERY button pressed; hold for %s to reset", hold)
			led.Blink(0)
			continue
		}
		elapsed := time.Since(since)
		if elapsed < hold {
			led.Blink(elapsed)
			continue
		}
		fired = true
		trigger()
		led.Release() // the reset was skipped
	}
}
