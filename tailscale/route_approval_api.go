package tailscale

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
)

var (
	errApprovalCredentials = errors.New("OAuth authentication failed. Check the saved client ID and secret and grant devices:routes write permission")
	errApprovalPermission  = errors.New("OAuth route approval was denied. Grant devices:routes write permission and use credentials from this device's tailnet")
	errApprovalUnavailable = errors.New("Unable to verify Tailscale route approval. Check internet access; the portal will check again automatically")
	errApprovalPending     = errors.New("Waiting for Tailscale to receive this device's current route advertisements")
	errApprovalReadback    = errors.New("Tailscale has not confirmed all route approvals. The portal will read the current approvals before trying again")
)

// approvalRequest sends a route-approval API request and maps failures to
// route-approval errors. Upstream bodies, URLs and transport errors are never
// exposed.
func (a *apiClient) approvalRequest(ctx context.Context, method, path, contentType string, body []byte, token string) ([]byte, error) {
	headers := map[string]string{"Accept": "application/json"}
	if contentType != "" {
		headers["Content-Type"] = contentType
	}
	status, data, _, err := a.send(ctx, method, path, token, headers, body)
	switch {
	case err != nil:
		return nil, errApprovalUnavailable
	case status == http.StatusUnauthorized:
		a.forget()
		return nil, errApprovalCredentials
	case status == http.StatusForbidden || status == http.StatusNotFound:
		return nil, errApprovalPermission
	case status < 200 || status >= 300:
		return nil, errApprovalUnavailable
	}
	return data, nil
}

type remoteRoutes struct {
	Advertised []string `json:"advertisedRoutes"`
	Enabled    []string `json:"enabledRoutes"`
}

func (a *apiClient) readRoutes(ctx context.Context, path, token string) (remoteRoutes, error) {
	data, err := a.approvalRequest(ctx, http.MethodGet, path, "", nil, token)
	if err != nil {
		return remoteRoutes{}, err
	}
	var result remoteRoutes
	var fields map[string]json.RawMessage
	if json.Unmarshal(data, &fields) != nil || fields["advertisedRoutes"] == nil || fields["enabledRoutes"] == nil || json.Unmarshal(data, &result) != nil {
		return remoteRoutes{}, errApprovalUnavailable
	}
	// Accept explicit null as an empty list, but never infer an absent field.
	result.Advertised, result.Enabled = nonNil(result.Advertised), nonNil(result.Enabled)
	for _, routes := range [][]string{result.Advertised, result.Enabled} {
		if len(routes) > 4096 {
			return remoteRoutes{}, errApprovalUnavailable
		}
		for i, route := range routes {
			p, err := netip.ParsePrefix(route)
			if err != nil || p != p.Masked() || p.Addr().Is4In6() {
				return remoteRoutes{}, errApprovalUnavailable
			}
			routes[i] = p.String()
		}
	}
	return result, nil
}

func containsRoutes(have, want []string) bool {
	for _, route := range want {
		if !slices.Contains(have, route) {
			return false
		}
	}
	return true
}

// approve is additive: preserve existing approvals, including pre-approved routes.
// Always read before a write, and read back even after a successful POST.
func (a *apiClient) approveRoutes(ctx context.Context, credential OAuthCredentials, deviceID string, desired []string, stillCurrent func() bool) error {
	token, err := a.accessToken(ctx, credential, "devices:routes")
	if err != nil {
		return err
	}
	path := "/device/" + url.PathEscape(deviceID) + "/routes"
	current, err := a.readRoutes(ctx, path, token)
	if err != nil {
		return err
	}
	if !containsRoutes(current.Advertised, desired) {
		return errApprovalPending
	}
	if containsRoutes(current.Enabled, desired) {
		return nil
	}
	if !stillCurrent() {
		return errApprovalPending
	}
	routes := append(slices.Clone(current.Enabled), desired...)
	slices.Sort(routes)
	routes = slices.Compact(routes)
	body, _ := json.Marshal(map[string][]string{"routes": routes})
	if _, err := a.approvalRequest(ctx, http.MethodPost, path, "application/json", body, token); err != nil {
		return err
	}
	after, err := a.readRoutes(ctx, path, token)
	if err != nil {
		return err
	}
	if !containsRoutes(after.Enabled, desired) || !containsRoutes(after.Advertised, desired) {
		return errApprovalReadback
	}
	return nil
}
