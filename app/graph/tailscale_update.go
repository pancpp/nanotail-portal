package graph

import (
	"context"
	"errors"

	"github.com/pancpp/nanotail-portal/app/graph/model"
	"github.com/pancpp/nanotail-portal/tailscale"
)

var ErrTailscaleUpdateAdmin = errors.New("Only portal administrators can check for or install Tailscale updates")

func clientUpdateModel(value tailscale.ClientUpdate, err error) (*model.TailscaleClientUpdate, error) {
	if err != nil {
		return nil, err
	}
	optional := func(value string) *string {
		if value == "" {
			return nil
		}
		return &value
	}
	return &model.TailscaleClientUpdate{
		CurrentVersion: value.CurrentVersion, LatestVersion: optional(value.LatestVersion),
		UpdateAvailable: value.UpdateAvailable, UrgentSecurityUpdate: value.UrgentSecurityUpdate,
		CheckedAt: value.CheckedAt, AutoUpdate: value.AutoUpdate, State: model.TailscaleUpdateState(value.State),
		TargetVersion: optional(value.TargetVersion), StartedAt: value.StartedAt, FinishedAt: value.FinishedAt,
	}, nil
}

// tailscaleClientUpdate is readable by every signed-in user: Overview shows
// the installed version to all of them.
func (r *queryResolver) tailscaleClientUpdate(ctx context.Context) (*model.TailscaleClientUpdate, error) {
	return clientUpdateModel(tailscale.GetClientUpdate(ctx))
}

func (r *mutationResolver) checkTailscaleUpdate(ctx context.Context) (*model.TailscaleClientUpdate, error) {
	if err := requireAdmin(ctx, ErrTailscaleUpdateAdmin); err != nil {
		return nil, err
	}
	return clientUpdateModel(tailscale.CheckClientUpdate(ctx))
}

func (r *mutationResolver) updateTailscale(ctx context.Context, version string) (*model.TailscaleClientUpdate, error) {
	if err := requireAdmin(ctx, ErrTailscaleUpdateAdmin); err != nil {
		return nil, err
	}
	return clientUpdateModel(tailscale.StartClientUpdate(ctx, version))
}
