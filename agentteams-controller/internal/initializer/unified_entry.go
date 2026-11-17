package initializer

import (
	"context"
	"fmt"
	"net"
	"net/url"
	"strings"

	ctrl "sigs.k8s.io/controller-runtime"
)

// unifiedEntryDefaultControllerURL is the in-container controller address used
// when the unified entry is enabled but the service (or an explicit controller
// URL) is not configured. It matches the embedded stack's controller port.
const unifiedEntryDefaultControllerURL = "http://127.0.0.1:8090"

// initUnifiedEntryRoutes registers the D41 single-entry front door on the
// gateway so clients only need one AgentTeams address:
//
//	/api       -> agentteams-service when configured, otherwise the controller
//	/dashboard -> dashboard upstream when configured
//
// The /api stage is intentionally a single upstream: agentteams-service owns
// the R1 route split (3 native + 2 transparent-proxy routes) and the closed
// face falls back to the controller byte-for-byte, so the gateway never has to
// distinguish data and execution planes by path prefix.
func (i *Initializer) initUnifiedEntryRoutes(ctx context.Context) error {
	logger := ctrl.Log.WithName("initializer").WithName("unified-entry")
	cfg := i.Config
	if !cfg.UnifiedEntryEnabled {
		return nil
	}

	// The gateway resource name must not collide with an existing Kubernetes
	// Service in the embedded stack, so the source is named after the entry
	// stage and the backend is selected by URL.
	const apiSource = "unified-entry-api"
	apiURL, backend := strings.TrimSpace(cfg.ServiceURL), "service"
	if apiURL == "" {
		apiURL, backend = strings.TrimSpace(cfg.ControllerURL), "controller"
	}
	if apiURL == "" && cfg.IsEmbedded {
		apiURL, backend = unifiedEntryDefaultControllerURL, "controller"
	}
	if apiURL == "" {
		logger.Info("unified entry: no /api backend configured; skipping stage",
			"service_url_set", cfg.ServiceURL != "", "controller_url_set", cfg.ControllerURL != "")
	} else {
		host, port, protocol, err := parseEntryURL(apiURL)
		if err != nil {
			return fmt.Errorf("/api backend %q: %w", apiURL, err)
		}
		if err := i.ensureCustomServiceSource(ctx, apiSource, host, port, protocol); err != nil {
			return fmt.Errorf("service source %s: %w", apiSource, err)
		}
		if err := i.Gateway.EnsureRoute(ctx, "unified-entry-api", nil, apiSource+"."+i.unifiedEntrySuffix(host), port, "/api"); err != nil {
			return fmt.Errorf("route unified-entry-api: %w", err)
		}
		logger.Info("unified entry /api route ready",
			"backend", backend, "internal", cfg.EntryInternalURL, "external", cfg.EntryExternalURL)
	}

	if dashboardURL := strings.TrimSpace(cfg.DashboardURL); dashboardURL != "" {
		host, port, protocol, err := parseEntryURL(dashboardURL)
		if err != nil {
			return fmt.Errorf("/dashboard backend %q: %w", dashboardURL, err)
		}
		if err := i.ensureCustomServiceSource(ctx, "unified-entry-dashboard", host, port, protocol); err != nil {
			return fmt.Errorf("service source unified-entry-dashboard: %w", err)
		}
		if err := i.Gateway.EnsureRoute(ctx, "unified-entry-dashboard", nil, "unified-entry-dashboard."+i.unifiedEntrySuffix(host), port, "/dashboard"); err != nil {
			return fmt.Errorf("route unified-entry-dashboard: %w", err)
		}
		logger.Info("unified entry /dashboard route ready", "url", dashboardURL)
	}

	return nil
}

// unifiedEntrySuffix mirrors the embedded/incluster service-source suffix
// convention: embedded static (IP) sources end in ".static", DNS ones in ".dns".
func (i *Initializer) unifiedEntrySuffix(host string) string {
	if i.Config.IsEmbedded || net.ParseIP(host) != nil {
		return "static"
	}
	return "dns"
}

// parseEntryURL validates a unified-entry backend URL and returns its host,
// port and scheme (used as the service-source protocol).
func parseEntryURL(raw string) (host string, port int, protocol string, err error) {
	u, err := url.Parse(raw)
	if err != nil {
		return "", 0, "", err
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return "", 0, "", fmt.Errorf("must be an http(s) URL")
	}
	if u.Hostname() == "" {
		return "", 0, "", fmt.Errorf("missing host")
	}
	host, port, err = parseHostPort(raw)
	if err != nil {
		return "", 0, "", err
	}
	return host, port, u.Scheme, nil
}
