package webserver

import (
	"context"
	"net/http"
	"slices"
	"strings"
	"sync"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/trace"

	"github.com/bondrenai/TriageLab/internal/auth"
	"github.com/bondrenai/TriageLab/internal/ticketflow"
)

// HTTP telemetry is opt-in like all instrumentation: without telemetry.Setup
// these are no-ops. Routes collapse to fixed patterns so metrics stay low
// cardinality; request bodies, query strings, and account names are never
// instrumented.
const instrumentation = "github.com/bondrenai/TriageLab/internal/webserver"

func tracer() trace.Tracer { return otel.Tracer(instrumentation) }

type httpInstruments struct {
	requests metric.Int64Counter
	duration metric.Float64Histogram
}

var loadHTTPInstruments = sync.OnceValue(func() *httpInstruments {
	m := otel.Meter(instrumentation)
	i := &httpInstruments{}
	i.requests, _ = m.Int64Counter("triagelab.http.requests", metric.WithDescription("HTTP requests handled by the private UI server"))
	i.duration, _ = m.Float64Histogram("triagelab.http.duration", metric.WithDescription("HTTP request handling time in seconds"), metric.WithExplicitBucketBoundaries(0.001, 0.005, 0.01, 0.05, 0.1, 0.5, 1, 5, 30))
	return i
})

func (i *httpInstruments) request(method, route string, status int, seconds float64) {
	if i == nil || i.requests == nil || i.duration == nil {
		return
	}
	attributes := []attribute.KeyValue{
		attribute.String("route", route),
		attribute.String("method", methodLabel(method)),
		attribute.Int("status", status),
	}
	i.requests.Add(context.Background(), 1, metric.WithAttributes(attributes...))
	i.duration.Record(context.Background(), seconds, metric.WithAttributes(attributes[:2]...))
}

// statusRecorder captures the response status for telemetry without altering
// response behavior.
type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (r *statusRecorder) WriteHeader(code int) {
	if r.status == 0 {
		r.status = code
	}
	r.ResponseWriter.WriteHeader(code)
}

func (r *statusRecorder) Write(b []byte) (int, error) {
	if r.status == 0 {
		r.status = http.StatusOK
	}
	return r.ResponseWriter.Write(b)
}

func (r *statusRecorder) statusCode() int {
	if r.status == 0 {
		return http.StatusOK
	}
	return r.status
}

// apiRoutes is the fixed label vocabulary for API paths. A {name} segment
// matches any single path segment.
var apiRoutes = func() [][]string {
	var routes [][]string
	for _, route := range []string{
		"/api/settings", "/api/runs", "/api/runs/{id}",
		"/api/runs/{id}/report.json", "/api/runs/{id}/report.md", "/api/runs/{id}/chat",
		"/api/runs/{id}/pause", "/api/runs/{id}/steer", "/api/runs/{id}/resume", "/api/runs/{id}/close",
		"/api/runs/{id}/cancel", "/api/runs/{id}/cleanup", "/api/runs/{id}/ticket-note",
		"/api/agents/status", "/api/agents/manifest", "/api/agents/definition",
		"/api/models/status", "/api/models/manifest", "/api/models/definition",
		"/api/mcp-servers/status", "/api/mcp-servers/manifest", "/api/mcp-servers/definition",
		"/api/sandboxes/status", "/api/sandboxes/manifest", "/api/sandboxes/definition",
		"/api/egress-policies/status", "/api/egress-policies/manifest", "/api/egress-policies/definition",
		"/api/repositories", "/api/repositories/configmap", "/api/repositories/{id}", "/api/repositories/{id}/refs",
		"/api/auth/session", "/api/auth/login", "/api/auth/logout",
		"/api/auth/oidc/start", "/api/auth/oidc/callback", "/api/auth/admin/audit",
		"/api/tickets",
		"/api/tickets/c/{id}/procedure", "/api/tickets/c/{id}/procedure/validate-condition",
		"/api/tickets/c/{id}/oauth/start",
		"/api/tickets/c/{id}/{ref}/procedure-preview", "/api/tickets/c/{id}/{ref}/route",
		"/api/tickets/c/{id}/{ref}/preview", "/api/tickets/c/{id}/{ref}/track", "/api/tickets/c/{id}/{ref}/refresh",
		"/api/tickets/c/{id}/{ref}/clarify", "/api/tickets/c/{id}/{ref}/approve",
		"/api/tickets/c/{id}/{ref}/pause", "/api/tickets/c/{id}/{ref}/resume",
	} {
		routes = append(routes, strings.Split(route, "/"))
	}
	return routes
}()

// routePattern collapses a request path to a fixed route label. No label
// carries request text: a path outside the vocabulary becomes "/api/other".
func routePattern(path string) string {
	if path == "/mcp" {
		return "/mcp"
	}
	if !strings.HasPrefix(path, "/api/") && !strings.HasPrefix(path, "/oauth/") && path != "/healthz" {
		return "static"
	}
	if path == "/healthz" || path == ticketflow.OAuthCallbackPath ||
		path == auth.OAuthTokenPath || path == auth.OAuthRevocationPath {
		return path
	}
	if !strings.HasPrefix(path, "/api/") {
		return "other"
	}
	path = strings.TrimSuffix(path, "/")
	// Management routes report under their collection.
	for _, collection := range []string{"/api/auth/admin/users", "/api/auth/admin/clients", "/api/tickets/connections"} {
		if path == collection || strings.HasPrefix(path, collection+"/") {
			return collection
		}
	}
	segments := strings.Split(path, "/")
	for _, route := range apiRoutes {
		if slices.EqualFunc(route, segments, func(pattern, segment string) bool {
			return pattern == segment || strings.HasPrefix(pattern, "{")
		}) {
			return strings.Join(route, "/")
		}
	}
	return "/api/other"
}

// methodLabel bounds the method label, which HTTP lets a client invent.
func methodLabel(method string) string {
	switch method {
	case http.MethodGet, http.MethodHead, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete, http.MethodOptions:
		return method
	}
	return "other"
}
