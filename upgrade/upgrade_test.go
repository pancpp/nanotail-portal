package upgrade

import (
	"context"
	"errors"
	"fmt"
	"testing"
)

func TestLifecycleBeforeInit(t *testing.T) {
	if Default() != nil || Requested() != nil {
		t.Fatal("upgrade service exists before Init")
	}
	if err := MarkReady(t.Context()); err != nil {
		t.Fatalf("MarkReady before Init: %v", err)
	}
	closed := false
	if err := Install(func() error { closed = true; return nil }); !errors.Is(err, ErrInstallUnsupported) || closed {
		t.Fatalf("Install before Init = %v, closed database %t", err, closed)
	}
	Abort()
	if (*Service)(nil).Busy() {
		t.Fatal("nil service reports an installation")
	}
}

func TestInstallKeepsDatabaseCloseFailure(t *testing.T) {
	gInstaller = NewInstaller(InstallerOptions{StateDir: t.TempDir(), ValidateHost: func(context.Context) error { return nil }}, nil, "linux", "arm64")
	t.Cleanup(func() { gInstaller = nil })
	closeErr := errors.New("database busy")
	if err := Install(func() error { return closeErr }); !errors.Is(err, closeErr) {
		t.Fatalf("Install = %v, want the database close error", err)
	}
}

func TestPublicErrorHidesCauses(t *testing.T) {
	for cause, code := range map[error]string{
		ErrInvalidVersion:        "UPGRADE_INVALID_VERSION",
		ErrNoService:             "UPGRADE_UNAVAILABLE",
		ErrInvalidPackage:        "UPGRADE_INVALID_PACKAGE",
		ErrNoTrustedKeys:         "UPGRADE_NO_TRUSTED_KEY",
		context.DeadlineExceeded: "UPGRADE_TIMEOUT",
	} {
		message, got, ok := PublicError(fmt.Errorf("%w: /private/path", cause))
		if !ok || got != code || message == "" {
			t.Errorf("PublicError(%v) = %q, %q, %t; want code %s", cause, message, got, ok, code)
		}
	}
	if _, _, ok := PublicError(errors.New("unexpected")); ok {
		t.Fatal("unknown error classified")
	}
}

func TestDownloadRejectsInvalidVersionBeforeWork(t *testing.T) {
	service := NewService(t.TempDir(), "v1.0.0", "linux", "arm64", nil, nil)
	if _, err := service.Download(t.Context(), "../../file"); !errors.Is(err, ErrInvalidVersion) {
		t.Fatalf("Download = %v, want ErrInvalidVersion", err)
	}
}
