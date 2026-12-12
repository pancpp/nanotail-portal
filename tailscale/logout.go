package tailscale

import (
	"context"
	"errors"
)

var ErrLogoutApply = errors.New("Unable to confirm Tailscale logout. It may already have applied. Reconnect over the LAN and reload connection settings before retrying")

// Logout signs out the current device through the CLI, serialized with other
// device mutations. It does not remove credentials stored by the portal.
func Logout(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, gTimeout)
	defer cancel()
	select {
	case gMutations <- struct{}{}:
		defer func() { <-gMutations }()
	case <-ctx.Done():
		return ErrConnectionUnavailable
	}
	if ctx.Err() != nil {
		return ErrConnectionUnavailable
	}
	// Invalidate prepared and running attempts before the write: even a lost
	// response must not leave an old attempt or sign-in link available to resume.
	gKeyRenewal = nil
	if _, err := run(ctx, "logout"); err != nil {
		return ErrLogoutApply
	}
	status, err := GetStatus(ctx)
	if err != nil || status.HaveNodeKey || status.BackendState != "NeedsLogin" || status.AuthURL != "" {
		return ErrLogoutApply
	}
	return nil
}
