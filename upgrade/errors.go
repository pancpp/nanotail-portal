package upgrade

import (
	"context"
	"errors"
)

// publicErrors maps upgrade failures to messages safe to show users and stable
// codes the WebUI recognizes. Internal causes stay available for server logs.
var publicErrors = []struct {
	cause   error
	message string
	code    string
}{
	{ErrInvalidVersion, "Select a valid release version", "UPGRADE_INVALID_VERSION"},
	{ErrNoService, "Upgrade management is unavailable on this device", "UPGRADE_UNAVAILABLE"},
	{ErrInvalidSelection, "Select the verified package version and SHA-256 digest", "UPGRADE_INVALID_SELECTION"},
	{ErrNoStagedPackage, "Download and verify an upgrade package before installing", "UPGRADE_NOT_STAGED"},
	{ErrInstallPending, "Another upgrade operation is in progress", "UPGRADE_BUSY"},
	{ErrMaintenanceBusy, "Another upgrade operation is in progress", "UPGRADE_BUSY"},
	{ErrInstallUnsupported, "Upgrade installation is not supported on this device", "UPGRADE_UNSUPPORTED"},
	{ErrInstallFailed, "Unable to prepare upgrade installation. Check local service logs.", "UPGRADE_INSTALL_FAILED"},
	{ErrUnavailable, "GitHub update checking is unavailable. Try again later.", "UPGRADE_UNAVAILABLE"},
	{ErrGitHubRateLimited, "GitHub's request limit was reached. Try again later.", "UPGRADE_RATE_LIMITED"},
	{ErrGitHubUnavailable, "Unable to contact GitHub Releases. Try again later.", "UPGRADE_GITHUB_UNAVAILABLE"},
	{ErrNoCompatiblePackage, "The latest GitHub release has no compatible package for this device.", "UPGRADE_NO_COMPATIBLE_PACKAGE"},
	{ErrBusy, "Another upgrade operation is in progress", "UPGRADE_BUSY"},
	{ErrTooLarge, "The upgrade package must be 128 MiB or smaller", "UPGRADE_TOO_LARGE"},
	{ErrNoTrustedKeys, "Upgrade packages cannot be verified because this device has no release signing key.", "UPGRADE_NO_TRUSTED_KEY"},
	{ErrInvalidPackage, "Package verification failed. The GitHub release package is not trusted or is incompatible with this device.", "UPGRADE_INVALID_PACKAGE"},
	{ErrVersionMismatch, "The release version changed. Check for updates again.", "UPGRADE_VERSION_MISMATCH"},
	{context.Canceled, "The upgrade request timed out or was canceled", "UPGRADE_TIMEOUT"},
	{context.DeadlineExceeded, "The upgrade request timed out or was canceled", "UPGRADE_TIMEOUT"},
}

// PublicError returns a user-safe message and code for an error returned by
// Service. Unrecognized errors return ok == false and must be treated as
// internal errors.
func PublicError(err error) (message, code string, ok bool) {
	for _, failure := range publicErrors {
		if errors.Is(err, failure.cause) {
			return failure.message, failure.code, true
		}
	}
	return "", "", false
}
