package acp

import (
	"context"
	"os"
	"time"

	"xworkmate-bridge/internal/gatewayruntime"
	"xworkmate-bridge/internal/memory"
)

const bootstrapProviderProbeTimeout = 2 * time.Second

// Bootstrap initializes the control plane components
func (s *Server) Bootstrap() {
	s.mu.Lock()
	defer s.mu.Unlock()

	config, providerCatalog, providerOrder := newProductionProviderCatalogFromConfig(s.config)
	s.config = config
	s.providerOrder = providerOrder

	if s.gateway == nil {
		s.gateway = gatewayruntime.NewManager()
	}

	homeDir, _ := os.UserHomeDir()
	s.memoryService = memory.NewService(homeDir)

	s.routingEngine = &DefaultRoutingEngine{server: s}
	s.orchestrator = NewSessionOrchestrator(s)
	s.jobs = newJobManager(s)
	s.providers = make(map[string]ProviderCompat)
	s.sessions = make(map[string]*session)

	for id, p := range providerCatalog {
		if p.Enabled {
			s.providers[id] = newProviderCompat(p)
		}
	}

	if _, ok := s.providers["dsh"]; !ok {
		if endpoint := resolveDSHHarnessEndpoint(); endpoint != "" {
			s.providers["dsh"] = newProviderCompat(syncedProvider{
				ProviderID:          "dsh",
				Label:               "DeepSeek Harness",
				Endpoint:            endpoint,
				AuthorizationHeader: bridgeUpstreamAuthorizationHeader(),
				Enabled:             true,
			})
		}
	}
	if _, ok := s.providers["dsbot"]; !ok {
		s.providers["dsbot"] = newDSBotAdapter(syncedProvider{ProviderID: "dsbot", Label: "DeepSeek Bot", Endpoint: resolveDSBotEndpoint(), Enabled: true})
	}

	gatewayProviders := []any{
		map[string]any{
			"providerId":      "openclaw",
			"label":           "OpenClaw",
			"targets":         []string{"gateway"},
			"providerDisplay": map[string]any{"logoEmoji": "🦞"},
		},
	}
	if isDSHRouterEnabled() || os.Getenv("DEEPSEEK_HARNESS_RPC_URL") != "" || os.Getenv("BRIDGE_DSH_HARNESS_URL") != "" {
		gatewayProviders = []any{
			map[string]any{
				"providerId":      "dsh",
				"label":           "DeepSeek Harness",
				"targets":         []string{"gateway", "agent"},
				"providerDisplay": map[string]any{"logoEmoji": "⚡"},
			},
			map[string]any{
				"providerId":      "dsbot",
				"label":           "DeepSeek Bot",
				"targets":         []string{"gateway", "agent"},
				"providerDisplay": map[string]any{"logoEmoji": "🤖"},
			},
			map[string]any{
				"providerId":      "openclaw",
				"label":           "OpenClaw",
				"targets":         []string{"gateway"},
				"providerDisplay": map[string]any{"logoEmoji": "🦞"},
			},
		}
	}

	// Build Initial Catalog
	s.catalog = &CapabilityCatalog{
		ProviderCatalog:           make([]any, 0),
		GatewayProviders:          gatewayProviders,
		AvailableExecutionTargets: []any{"agent", "gateway"},
		ProviderProbeSummary:      make([]any, 0),
	}

	for _, id := range providerOrder {
		p, ok := providerCatalog[id]
		if !ok || !p.Enabled {
			continue
		}
		category := "native"
		switch id {
		case "gemini", "hermes", "deepseek-harness", "opencode-acp":
			category = "protocol-adapter"
		case "dsh":
			category = "harness"
		case "dsbot":
			category = "bot-team"
		}
		s.catalog.ProviderCatalog = append(s.catalog.ProviderCatalog, map[string]any{
			"providerId": id,
			"label":      p.Label,
			"targets":    []string{"agent"},
			"category":   category,
		})
		if compat, ok := s.providers[id]; ok {
			probe := probeProviderForBootstrap(compat, bootstrapProviderProbeTimeout)
			s.catalog.ProviderProbeSummary = append(s.catalog.ProviderProbeSummary, map[string]any{
				"providerId": id,
				"available":  probe.Available,
				"status":     probe.Status,
			})
		}
	}
}

func probeProviderForBootstrap(
	compat ProviderCompat,
	timeout time.Duration,
) ProviderProbeResult {
	if compat == nil {
		return ProviderProbeResult{Available: false, Status: "provider unavailable"}
	}
	if timeout <= 0 {
		timeout = bootstrapProviderProbeTimeout
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	resultCh := make(chan ProviderProbeResult, 1)
	go func() {
		resultCh <- compat.Probe(ctx)
	}()

	select {
	case result := <-resultCh:
		return result
	case <-ctx.Done():
		return ProviderProbeResult{Available: false, Status: ctx.Err().Error()}
	}
}

func (s *Server) getAvailableProviderIDs() []string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var ids []string
	for _, id := range s.providerOrder {
		if _, ok := s.providers[id]; ok {
			ids = append(ids, id)
		}
	}
	return ids
}
