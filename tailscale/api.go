package tailscale

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const (
	tailscaleAPI     = "https://api.tailscale.com/api/v2"
	maxAPIResponse   = 1 << 20
	apiTokenLifetime = 86400
)

// OAuthCredentials are sent only to Tailscale's token endpoint, never returned
// to the browser or written to logs.
type OAuthCredentials struct{ ClientID, ClientSecret string }

// errAPITransport reports a failed request or an oversized response. Callers
// map it to their own user-facing error; transport details are never shown.
var errAPITransport = errors.New("Tailscale API request failed")

// apiClient calls the Tailscale API with OAuth client credentials for route
// approval and peer-relay policy. It caches one access token per scope and is
// used only while Client.mutations is held.
type apiClient struct {
	load       func(context.Context) (OAuthCredentials, error)
	http       *http.Client
	credential OAuthCredentials
	tokens     map[string]apiToken
}

type apiToken struct {
	value   string
	expires time.Time
}

func newAPIClient(load func(context.Context) (OAuthCredentials, error), client *http.Client) *apiClient {
	if client == nil {
		client = &http.Client{}
	}
	secured := *client
	secured.Timeout = 15 * time.Second
	// A redirect must never carry an OAuth secret or bearer token elsewhere.
	secured.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &apiClient{load: load, http: &secured}
}

// WithOAuth enables OAuth route approval and peer-relay policy updates, using
// credentials from load. Configure it before sharing the client.
func (c *Client) WithOAuth(load func(context.Context) (OAuthCredentials, error), client *http.Client) *Client {
	c.api = newAPIClient(load, client)
	c.approval = &routeApproval{}
	return c
}

// forget drops cached tokens, for example after credentials change or a 401.
func (a *apiClient) forget() {
	a.credential = OAuthCredentials{}
	a.tokens = nil
}

// send performs one API request and returns the status, body and ETag.
func (a *apiClient) send(ctx context.Context, method, path, token string, headers map[string]string, body []byte) (int, []byte, string, error) {
	req, err := http.NewRequestWithContext(ctx, method, tailscaleAPI+path, bytes.NewReader(body))
	if err != nil {
		return 0, nil, "", errAPITransport
	}
	for name, value := range headers {
		req.Header.Set(name, value)
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	response, err := a.http.Do(req)
	if err != nil {
		return 0, nil, "", errAPITransport
	}
	defer response.Body.Close()
	data, err := io.ReadAll(io.LimitReader(response.Body, maxAPIResponse+1))
	if err != nil || len(data) > maxAPIResponse {
		return 0, nil, "", errAPITransport
	}
	return response.StatusCode, data, response.Header.Get("ETag"), nil
}

// accessToken returns a cached or new access token for scope. Failures use
// the route-approval errors, which peer relay maps to its own.
func (a *apiClient) accessToken(ctx context.Context, credential OAuthCredentials, scope string) (string, error) {
	if credential != a.credential {
		a.forget()
		a.credential = credential
	}
	if token, ok := a.tokens[scope]; ok && time.Now().Add(time.Minute).Before(token.expires) {
		return token.value, nil
	}
	form := url.Values{
		"grant_type": {"client_credentials"}, "client_id": {credential.ClientID},
		"client_secret": {credential.ClientSecret}, "scope": {scope},
	}
	status, data, _, err := a.send(ctx, http.MethodPost, "/oauth/token", "", map[string]string{
		"Accept": "application/json", "Content-Type": "application/x-www-form-urlencoded",
	}, []byte(form.Encode()))
	switch {
	case err != nil:
		return "", errApprovalUnavailable
	case status == http.StatusUnauthorized:
		a.forget()
		return "", errApprovalCredentials
	case status == http.StatusBadRequest:
		return "", errApprovalCredentials
	case status == http.StatusForbidden || status == http.StatusNotFound:
		return "", errApprovalPermission
	case status < 200 || status >= 300:
		return "", errApprovalUnavailable
	}
	var result struct {
		Token   string `json:"access_token"`
		Type    string `json:"token_type"`
		Expires int    `json:"expires_in"`
	}
	if json.Unmarshal(data, &result) != nil || result.Token == "" || len(result.Token) > 8192 ||
		strings.ContainsAny(result.Token, " \t\r\n") || !strings.EqualFold(result.Type, "Bearer") || result.Expires <= 0 || result.Expires > apiTokenLifetime {
		return "", errApprovalCredentials
	}
	if a.tokens == nil {
		a.tokens = map[string]apiToken{}
	}
	a.tokens[scope] = apiToken{value: result.Token, expires: time.Now().Add(time.Duration(result.Expires) * time.Second)}
	return result.Token, nil
}
