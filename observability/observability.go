// Package observability shows from outside how an application is doing:
// metrics for Prometheus, traces for OpenTelemetry, and health checks.
package observability

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/pprof"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracehttp"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/trace"
)

// NewRegistry returns a registry with metrics of the Go runtime and the process.
func NewRegistry() *prometheus.Registry {
	r := prometheus.NewRegistry()
	r.MustRegister(collectors.NewGoCollector(), collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}))
	return r
}

// Check reports whether something works.
type Check func(ctx context.Context) error

// Health collects checks.
type Health struct {
	draining atomic.Bool
	mu       sync.Mutex
	checks   []check
}

type check struct {
	name     string
	required bool
	run      Check
}

// Add registers a check that has to pass for the instance to get requests.
func (h *Health) Add(name string, c Check) { h.add(check{name, true, c}) }

// Watch registers a check of something that the instance can do without. Its
// result is shown, but does not make the instance unready.
func (h *Health) Watch(name string, c Check) { h.add(check{name, false, c}) }

func (h *Health) add(c check) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.checks = append(h.checks, c)
}

// Drain makes the instance unready for good, because it is about to stop.
func (h *Health) Drain() { h.draining.Store(true) }

// Run runs all checks at the same time and returns "ok" or the problem of each.
func (h *Health) Run(ctx context.Context) (ready bool, results map[string]string) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	h.mu.Lock()
	checks := slices.Clone(h.checks)
	h.mu.Unlock()
	errs := make([]error, len(checks))
	var wg sync.WaitGroup
	for i := range checks {
		wg.Go(func() { errs[i] = checks[i].run(ctx) })
	}
	wg.Wait()
	ready, results = !h.draining.Load(), map[string]string{}
	for i, c := range checks {
		results[c.name] = "ok"
		if errs[i] != nil {
			ready, results[c.name] = ready && !c.required, errs[i].Error()
		}
	}
	return ready, results
}

// Handler answers operators and machines, not users: /metrics, /healthz (the
// process is alive), /readyz (it can serve requests) and, if wanted, the Go
// profiler. It belongs on an address that is not public.
func Handler(r *prometheus.Registry, h *Health, profiler bool) http.Handler {
	mux := http.NewServeMux()
	mux.Handle("GET /metrics", promhttp.HandlerFor(r, promhttp.HandlerOpts{}))
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("ok\n")) })
	mux.HandleFunc("GET /readyz", func(w http.ResponseWriter, r *http.Request) {
		ready, results := h.Run(r.Context())
		w.Header().Set("Content-Type", "application/json")
		if !ready {
			w.WriteHeader(http.StatusServiceUnavailable)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"ready": ready, "checks": results})
	})
	if profiler {
		mux.HandleFunc("GET /debug/pprof/", pprof.Index)
		mux.HandleFunc("GET /debug/pprof/profile", pprof.Profile)
		mux.HandleFunc("GET /debug/pprof/trace", pprof.Trace)
	}
	return mux
}

// CheckHealth asks a running instance whether it is alive. Containers without
// a shell use it as their health check.
func CheckHealth(addr string) error {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return err
	}
	if host == "" || host == "0.0.0.0" || host == "::" {
		host = "127.0.0.1"
	}
	c := http.Client{Timeout: 3 * time.Second}
	resp, err := c.Get("http://" + net.JoinHostPort(host, port) + "/healthz")
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return errors.New(resp.Status)
	}
	return nil
}

// StartTracing sends traces to an OpenTelemetry collector, such as
// http://localhost:4318. share is the part of requests to trace, from 0 to 1.
// Call stop to send what is left.
func StartTracing(ctx context.Context, service, endpoint string, share float64) (stop func(context.Context) error, err error) {
	exporter, err := otlptracehttp.New(ctx, otlptracehttp.WithEndpointURL(endpoint+"/v1/traces"))
	if err != nil {
		return nil, fmt.Errorf("tracing: %w", err)
	}
	p := sdktrace.NewTracerProvider(sdktrace.WithBatcher(exporter), sdktrace.WithSampler(sdktrace.ParentBased(sdktrace.TraceIDRatioBased(share))),
		sdktrace.WithResource(resource.NewSchemaless(attribute.String("service.name", service))))
	otel.SetTracerProvider(p)
	otel.SetTextMapPropagator(propagation.TraceContext{})
	return p.Shutdown, nil
}

// Tracer returns the tracer of the framework. Without StartTracing it does
// nothing.
func Tracer() trace.Tracer { return otel.Tracer("github.com/memran/marwa-go") }

// Span traces a step.
func Span(ctx context.Context, name string, f func(ctx context.Context) error) error {
	ctx, span := Tracer().Start(ctx, name)
	defer span.End()
	err := f(ctx)
	if err != nil {
		span.SetStatus(codes.Error, err.Error())
	}
	return err
}

// QueryTracer traces queries of pgx, without their arguments.
type QueryTracer struct{}

func (QueryTracer) TraceQueryStart(ctx context.Context, _ *pgx.Conn, d pgx.TraceQueryStartData) context.Context {
	if !trace.SpanFromContext(ctx).IsRecording() {
		return ctx
	}
	ctx, _ = Tracer().Start(ctx, "sql", trace.WithSpanKind(trace.SpanKindClient), trace.WithAttributes(attribute.String("db.system.name", "postgresql"), attribute.String("db.query.text", d.SQL)))
	return context.WithValue(ctx, querySpan{}, true)
}

type querySpan struct{}

func (QueryTracer) TraceQueryEnd(ctx context.Context, _ *pgx.Conn, d pgx.TraceQueryEndData) {
	if ctx.Value(querySpan{}) == nil {
		return
	}
	span := trace.SpanFromContext(ctx)
	if d.Err != nil {
		span.SetStatus(codes.Error, d.Err.Error())
	}
	span.End()
}
