package tailscale

import (
	"fmt"
	"net/http"
	"testing"
)

func TestAPIClientCachesOneTokenPerScope(t *testing.T) {
	requests := map[string]int{}
	api := newAPIClient(nil, &http.Client{Transport: approvalTransport(func(req *http.Request) (*http.Response, error) {
		if err := req.ParseForm(); err != nil {
			t.Fatal(err)
		}
		scope := req.PostForm.Get("scope")
		requests[scope]++
		return approvalResponse(200, fmt.Sprintf(`{"access_token":"%s-%d","token_type":"Bearer","expires_in":3600}`, scope, requests[scope])), nil
	})})
	credential := OAuthCredentials{"id", "secret"}
	for range 2 {
		for _, scope := range []string{"devices:routes", "policy_file"} {
			if token, err := api.accessToken(t.Context(), credential, scope); err != nil || token != scope+"-1" {
				t.Fatalf("%s token = %q, %v", scope, token, err)
			}
		}
	}
	if requests["devices:routes"] != 1 || requests["policy_file"] != 1 {
		t.Fatalf("alternating scopes fetched tokens again: %v", requests)
	}
	if token, err := api.accessToken(t.Context(), OAuthCredentials{"other", "secret"}, "policy_file"); err != nil || token != "policy_file-2" {
		t.Fatalf("changed credential reused a token: %q, %v", token, err)
	}
	if len(api.tokens) != 1 {
		t.Fatalf("tokens for the old credential kept: %v", api.tokens)
	}
}
