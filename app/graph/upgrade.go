package graph

import (
	"context"
	"errors"
	"time"

	"github.com/pancpp/nanotail-portal/app/graph/model"
	"github.com/pancpp/nanotail-portal/upgrade"
)

var ErrUpgradeAdmin = errors.New("Only portal administrators can manage upgrades")

// upgradeOperationError limits upgrade-specific presentation to these resolvers.
// Its cause remains available to server logging without exposing internal paths.
type upgradeOperationError struct{ cause error }

func (e *upgradeOperationError) Error() string { return e.cause.Error() }
func (e *upgradeOperationError) Unwrap() error { return e.cause }

func upgradeFailure(err error) error {
	if err == nil {
		return nil
	}
	return &upgradeOperationError{cause: err}
}

// UpgradeErrorDetails returns safe public details for recognized upgrade failures.
// Unrecognized errors use the application's normal internal-error presenter.
func UpgradeErrorDetails(err error) (message, code string, ok bool) {
	if errors.Is(err, ErrUpgradeAdmin) {
		return ErrUpgradeAdmin.Error(), "FORBIDDEN", true
	}
	var operation *upgradeOperationError
	if !errors.As(err, &operation) {
		return "", "", false
	}
	return upgrade.PublicError(operation.cause)
}

func (r *queryResolver) upgradeStatus(ctx context.Context) (*upgrade.Status, error) {
	if err := requireAdmin(ctx, ErrUpgradeAdmin); err != nil {
		return nil, err
	}
	if r.Upgrades == nil {
		return nil, upgradeFailure(upgrade.ErrNoService)
	}
	status := r.Upgrades.Status()
	return &status, nil
}

func (r *mutationResolver) checkForUpdates(ctx context.Context) (*upgrade.Status, error) {
	if err := requireAdmin(ctx, ErrUpgradeAdmin); err != nil {
		return nil, err
	}
	if r.Upgrades == nil {
		return nil, upgradeFailure(upgrade.ErrNoService)
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	status, err := r.Upgrades.Check(ctx)
	if err != nil {
		return nil, upgradeFailure(err)
	}
	return &status, nil
}

func (r *mutationResolver) downloadUpgrade(ctx context.Context, version string) (*upgrade.Status, error) {
	if err := requireAdmin(ctx, ErrUpgradeAdmin); err != nil {
		return nil, err
	}
	if r.Upgrades == nil {
		return nil, upgradeFailure(upgrade.ErrNoService)
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	status, err := r.Upgrades.Download(ctx, version)
	if err != nil {
		return nil, upgradeFailure(err)
	}
	return &status, nil
}

func (r *mutationResolver) installUpgrade(ctx context.Context, version, digest string) (*model.UpgradeInstallResult, error) {
	if err := requireAdmin(ctx, ErrUpgradeAdmin); err != nil {
		return nil, err
	}
	request := queryContextValue(ctx)
	if r.Upgrades == nil || request == nil || request.AfterResponse == nil {
		return nil, upgradeFailure(upgrade.ErrNoService)
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	installation, err := r.Upgrades.PrepareInstall(ctx, version, digest)
	if err != nil {
		return nil, upgradeFailure(err)
	}
	// Durable preparation must always hand off, even if the client disconnects.
	request.AfterResponse(r.Upgrades.ScheduleInstall)
	return &model.UpgradeInstallResult{Accepted: true, Installation: installation}, nil
}
