package app

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/99designs/gqlgen/graphql/handler"
	"github.com/99designs/gqlgen/graphql/handler/transport"
	"github.com/pancpp/nanotail-portal/app/graph"
	"github.com/pancpp/nanotail-portal/database"
	"github.com/pancpp/nanotail-portal/device"
	"github.com/pancpp/nanotail-portal/tailscale"
)

// fakeTailscale emulates the tailscale CLI for resolver tests. It reports a
// status and preferences, applies the writes the portal sends, and records
// every command. fail makes a command fail; keys are as in commandName.
type fakeTailscale struct {
	mu       sync.Mutex
	status   map[string]any
	prefs    map[string]any
	version  string // installed version
	upstream string // latest version on the track
	unit     string // "systemctl show" output for the update unit
	fail     map[string]error
	commands [][]string
	writes   [][]string
}

// useFakeTailscale points package tailscale at a fake CLI for a running,
// signed-in device that advertises an exit node.
func useFakeTailscale(t *testing.T) *fakeTailscale {
	t.Helper()
	fake := &fakeTailscale{
		status:   runningStatus(),
		prefs:    map[string]any{"WantRunning": true, "AdvertiseRoutes": []string{"0.0.0.0/0", "::/0"}},
		version:  "1.102.4",
		upstream: "1.106.5",
		unit:     "LoadState=not-found\nActiveState=inactive\nSubState=dead\nResult=success\n",
		fail:     map[string]error{},
	}
	tailscale.Init(tailscale.Options{Runner: fake})
	return fake
}

func runningStatus() map[string]any {
	return map[string]any{"BackendState": "Running", "HaveNodeKey": true, "Self": map[string]any{
		"ID": "nSelf", "PublicKey": "nodekey:current", "KeyExpiry": time.Now().Add(time.Hour),
	}}
}

// commandName is "status", "prefs", "login" (interactive sign-in), "version",
// the subcommand itself, such as "up", "down", "logout" or "set", or for the
// update unit "systemctl" and "systemd-run".
func commandName(binary string, args []string) string {
	switch {
	case binary == "systemctl" || binary == "systemd-run":
		return binary
	case len(args) >= 2 && args[0] == "debug" && args[1] == "prefs":
		return "prefs"
	case args[0] == "debug":
		return "login"
	default:
		return args[0]
	}
}

func (f *fakeTailscale) Run(_ context.Context, binary string, args ...string) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.commands = append(f.commands, args)
	name := commandName(binary, args)
	if !slices.Contains([]string{"status", "prefs", "version", "systemctl"}, name) {
		f.writes = append(f.writes, args)
	}
	if err := f.fail[name]; err != nil {
		return nil, err
	}
	switch name {
	case "systemctl":
		if args[0] == "show" {
			return []byte(f.unit), nil
		}
	case "systemd-run":
		f.unit = "LoadState=loaded\nActiveState=active\nSubState=running\nResult=success\nDescription=Tailscale update to " + f.upstream + "\n"
	case "version":
		upstream := ""
		if slices.Contains(args, "--upstream") {
			upstream = f.upstream
		}
		return json.Marshal(map[string]string{"short": f.version, "upstream": upstream})
	case "status":
		return json.Marshal(f.status)
	case "prefs":
		return json.Marshal(f.prefs)
	case "up", "down":
		f.prefs["WantRunning"] = name == "up"
	case "logout":
		f.status = map[string]any{"BackendState": "NeedsLogin"}
	case "set":
		f.set(args[1:])
	}
	return nil, nil
}

// set applies the "tailscale set" flags the portal sends.
func (f *fakeTailscale) set(flags []string) {
	routes, _ := f.prefs["AdvertiseRoutes"].([]string)
	subnets := slices.DeleteFunc(slices.Clone(routes), func(route string) bool { return route == "0.0.0.0/0" || route == "::/0" })
	exitNode := len(subnets) != len(routes)
	for _, flag := range flags {
		name, value, _ := strings.Cut(strings.TrimPrefix(flag, "--"), "=")
		switch name {
		case "advertise-routes":
			subnets = []string{}
			if value != "" {
				subnets = strings.Split(value, ",")
			}
		case "advertise-exit-node":
			exitNode = value == "true"
		case "relay-server-port":
			if port, err := strconv.Atoi(value); err == nil {
				f.prefs["RelayServerPort"] = port
			} else {
				delete(f.prefs, "RelayServerPort")
			}
		}
	}
	if exitNode {
		subnets = append(subnets, "0.0.0.0/0", "::/0")
	}
	f.prefs["AdvertiseRoutes"] = subnets
}

// setupTailscaleUsers creates an administrator and a regular user.
func setupTailscaleUsers(t *testing.T) (admin, regular *database.User) {
	t.Helper()
	db := setupAuthDatabase(t, t.Context())
	admin, regular = &database.User{Username: "admin", Role: "admin"}, &database.User{Username: "user", Role: "user"}
	for _, user := range []*database.User{admin, regular} {
		if _, err := db.NewInsert().Model(user).Exec(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	return admin, regular
}

type hostRoutingMock struct{}

func (hostRoutingMock) RoutingStatus(context.Context) (device.RoutingStatus, error) {
	enabled := true
	return device.RoutingStatus{LANInterface: "eth0", DefaultSubnetRoutes: []string{"192.168.42.0/24"}, IPv4Forwarding: &enabled, IPv6Forwarding: &enabled}, nil
}

// tailscaleGraphQL sends one GraphQL request as user pid (0 for no identity).
// The LAN routing reader defaults to hostRoutingMock.
func tailscaleGraphQL(t *testing.T, pid int64, query string, variables any, hosts ...graph.RoutingHostReader) map[string]json.RawMessage {
	t.Helper()
	var host graph.RoutingHostReader = hostRoutingMock{}
	if len(hosts) > 0 {
		host = hosts[0]
	}
	server := handler.New(graph.NewExecutableSchema(graph.Config{Resolvers: &graph.Resolver{RoutingHost: host}}))
	server.AddTransport(transport.POST{})
	server.SetErrorPresenter(presentGraphQLError)
	body, err := json.Marshal(map[string]any{"query": query, "variables": variables})
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	if pid != 0 {
		ctx = context.WithValue(ctx, graph.QUERY_CONTEXT_KEY, &graph.ContextValue{UserPID: pid})
	}
	req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/query", strings.NewReader(string(body)))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	server.ServeHTTP(w, req)
	if w.Code != http.StatusOK && w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("HTTP %d: %s", w.Code, w.Body.String())
	}
	var result map[string]json.RawMessage
	if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	return result
}

// requireGraphQLResult checks for data want, or, if wantErr is set, for that
// single error message with null data.
func requireGraphQLResult(t *testing.T, result map[string]json.RawMessage, want, wantErr string) {
	t.Helper()
	if wantErr == "" {
		if len(result["errors"]) != 0 || string(result["data"]) != want {
			t.Fatalf("result=%s, want data %s", result, want)
		}
		return
	}
	var errs []struct{ Message string }
	if err := json.Unmarshal(result["errors"], &errs); err != nil {
		t.Fatalf("result=%s: %v", result, err)
	}
	if len(errs) != 1 || errs[0].Message != wantErr || string(result["data"]) != "null" {
		t.Fatalf("result=%s, want error %q", result, wantErr)
	}
}
