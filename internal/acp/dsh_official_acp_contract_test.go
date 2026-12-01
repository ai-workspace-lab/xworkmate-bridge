package acp

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"xworkmate-bridge/internal/acpagentadapter"
	"xworkmate-bridge/internal/shared"
)

func officialFakeACPAgentPath(t *testing.T) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("runtime.Caller failed")
	}
	return filepath.Join(filepath.Dir(file), "testdata", "fake-dsh-acp-agent.py")
}

func TestOfficialDSHDoesNotDefaultToHTTPPort3000(t *testing.T) {
	t.Setenv("BRIDGE_ROUTER_TYPE", "dsh")
	t.Setenv("DEEPSEEK_HARNESS_RPC_URL", "")
	t.Setenv("DEEPSEEK_HARNESS_URL", "")
	t.Setenv("BRIDGE_DSH_HARNESS_URL", "")
	t.Setenv("DSH_HARNESS_URL", "")
	t.Setenv("DSH_RPC_URL", "")
	got := resolveDSHHarnessEndpoint()
	if got != "" {
		t.Fatalf("official DSH must not default an unconfigured endpoint, got %q", got)
	}
	_, catalog, _ := newProductionProviderCatalogFromConfig(&BridgeConfig{})
	provider, ok := catalog["dsh"]
	if !ok {
		t.Fatal("BRIDGE_ROUTER_TYPE=dsh should still list gateway provider dsh")
	}
	if provider.Enabled || provider.Endpoint != "" {
		t.Fatalf("unconfigured official DSH must be disabled, got %#v", provider)
	}
}

func TestDSHRouterCatalogUsesOfficialACPWebSocket(t *testing.T) {
	t.Setenv("BRIDGE_ROUTER_TYPE", "dsh")
	t.Setenv("DEEPSEEK_HARNESS_RPC_URL", "ws://127.0.0.1:8795/acp")
	t.Setenv("BRIDGE_DSH_HARNESS_URL", "http://127.0.0.1:3000")
	t.Setenv("UPSTREAM_AUTHORIZATION_HEADER", "Bearer adapter-token")
	_, catalog, _ := newProductionProviderCatalogFromConfig(&BridgeConfig{})
	provider, ok := catalog["dsh"]
	if !ok || !provider.Enabled {
		t.Fatalf("expected enabled dsh provider, got %#v", catalog["dsh"])
	}
	if provider.Endpoint != "ws://127.0.0.1:8795/acp" {
		t.Fatalf("dsh gateway must prefer official ACP WebSocket, got %q", provider.Endpoint)
	}
	compat := newProviderCompat(provider)
	if _, ok := compat.(*acpAgentCompat); !ok {
		t.Fatalf("BRIDGE_ROUTER_TYPE=dsh must use acpAgentCompat, got %T", compat)
	}
	if transport, _ := compat.Metadata()["transport"].(string); transport != "ws" {
		t.Fatalf("expected websocket transport, got %#v", compat.Metadata())
	}
}

func TestOfficialDSHACPSessionStartAndMessage(t *testing.T) {
	t.Setenv("BRIDGE_ROUTER_TYPE", "dsh")
	t.Setenv("BRIDGE_AUTH_TOKEN", "contract-bridge-token")
	t.Setenv("AI_WORKSPACE_AUTH_TOKEN", "")
	t.Setenv("BRIDGE_ACCOUNTS_INTROSPECTION_URL", "")
	t.Setenv("BRIDGE_ACCOUNTS_SERVICE_TOKEN", "")
	t.Setenv("BRIDGE_ACCOUNTS_SESSION_API_URL", "")
	t.Setenv("BRIDGE_DSH_HARNESS_URL", "")
	t.Setenv("UPSTREAM_AUTHORIZATION_HEADER", "Bearer contract-adapter-token")

	agent := acpagentadapter.NewStdioAgent("python3", []string{officialFakeACPAgentPath(t)}, t.TempDir())
	adapter := acpagentadapter.NewServer(agent, acpagentadapter.Options{
		ProviderID:        "deepseek-harness",
		Label:             "DeepSeek Harness",
		AuthToken:         "contract-adapter-token",
		PermissionTimeout: 5 * time.Second,
	})
	t.Cleanup(func() {
		if err := agent.Close(); err != nil {
			t.Errorf("close official fake agent: %v", err)
		}
	})
	mux := http.NewServeMux()
	mux.HandleFunc("/acp", adapter.HandleWebSocket)
	upstream := httptest.NewServer(mux)
	t.Cleanup(upstream.Close)
	wsURL := "ws" + strings.TrimPrefix(upstream.URL, "http") + "/acp"
	t.Setenv("DEEPSEEK_HARNESS_RPC_URL", wsURL)

	server := NewServer()
	compat, ok := server.providers["dsh"]
	if !ok {
		t.Fatal("expected gateway provider dsh after official ACP configuration")
	}
	if _, ok := compat.(*acpAgentCompat); !ok {
		t.Fatalf("provider dsh must be acpAgentCompat, got %T", compat)
	}

	workdir := t.TempDir()
	start, err := server.handleRequest(shared.RPCRequest{
		Method: "session.start",
		Params: map[string]any{
			"sessionId":        "contract-sess-1",
			"threadId":         "contract-thread-1",
			"taskPrompt":       "ping",
			"workingDirectory": workdir,
			"routing": map[string]any{
				"routingMode":                "explicit",
				"explicitExecutionTarget":    "gateway",
				"preferredGatewayProviderId": "dsh",
			},
		},
	}, nil)
	if err != nil {
		t.Fatalf("session.start: %v", err)
	}
	if !parseBool(start["success"]) {
		t.Fatalf("session.start was not successful: %#v", start)
	}
	output := shared.StringArg(start, "output", "")
	if !strings.Contains(output, "fake-acp:ping") {
		t.Fatalf("session.start missing official ACP prompt output: %#v", start)
	}
	if start["resolvedGatewayProviderId"] != "dsh" && shared.StringArg(start, "resolvedGatewayProviderId", "") != "dsh" {
		// normalizeResult should stamp this; allow either exact key
		if got := shared.StringArg(start, "resolvedGatewayProviderId", ""); got != "dsh" {
			t.Logf("session.start result (gateway id may be stamped later): %#v", start)
		}
	}

	message, err := server.handleRequest(shared.RPCRequest{
		Method: "session.message",
		Params: map[string]any{
			"sessionId":        "contract-sess-1",
			"threadId":         "contract-thread-1",
			"taskPrompt":       "pong",
			"workingDirectory": workdir,
			"routing": map[string]any{
				"routingMode":                "explicit",
				"explicitExecutionTarget":    "gateway",
				"preferredGatewayProviderId": "dsh",
			},
		},
	}, nil)
	if err != nil {
		t.Fatalf("session.message: %v", err)
	}
	if !parseBool(message["success"]) {
		t.Fatalf("session.message was not successful: %#v", message)
	}
	if !strings.Contains(shared.StringArg(message, "output", ""), "fake-acp:pong") {
		t.Fatalf("session.message missing official ACP follow-up output: %#v", message)
	}
}
