package router

import (
	"context"
	"net/http"
	"slices"
	"strconv"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"
	"log/slog"

	"github.com/memran/marwa-go/apperr"
	"github.com/memran/marwa-go/logging"
	"github.com/memran/marwa-go/observability"
	"github.com/memran/marwa-go/security"
)

// CORS lets pages of other origins, such as https://app.example.com, use the
// API with cookies.
func CORS(origins []string) Middleware {
	return func(next Handler) Handler {
		return func(c *Context) error {
			origin, h := c.Request.Header.Get("Origin"), c.Writer.Header()
			h.Add("Vary", "Origin")
			if origin == "" || !slices.Contains(origins, origin) {
				return next(c)
			}
			h.Set("Access-Control-Allow-Origin", origin)
			h.Set("Access-Control-Allow-Credentials", "true")
			h.Set("Access-Control-Expose-Headers", "X-Request-ID, Retry-After")
			if c.Request.Method == http.MethodOptions && c.Request.Header.Get("Access-Control-Request-Method") != "" {
				h.Set("Access-Control-Allow-Methods", "GET, POST, PUT, PATCH, DELETE")
				h.Set("Access-Control-Allow-Headers", "Authorization, Content-Type")
				h.Set("Access-Control-Max-Age", "600")
				c.Writer.WriteHeader(http.StatusNoContent)
				return nil
			}
			return next(c)
		}
	}
}

// Limit allows each key n requests in every window. An empty key is not limited.
func Limit(l security.Limiter, n int, window time.Duration, key func(c *Context) string) Middleware {
	return func(next Handler) Handler {
		return func(c *Context) error {
			if k := key(c); k != "" {
				if ok, wait := l.Allow(c, k, n, window); !ok {
					c.Writer.Header().Set("Retry-After", strconv.Itoa(int(wait.Seconds())+1))
					return apperr.TooMany("too many requests; try again in %d seconds", int(wait.Seconds())+1)
				}
			}
			return next(c)
		}
	}
}

// Timeout ends the context of a request after a while.
func Timeout(d time.Duration) Middleware {
	return func(next Handler) Handler {
		return func(c *Context) error {
			ctx, cancel := context.WithTimeout(c.Request.Context(), d)
			defer cancel()
			c.SetContext(ctx)
			return next(c)
		}
	}
}

// Trace makes a span for every request.
func Trace() Middleware {
	return func(next Handler) Handler {
		return func(c *Context) error {
			ctx := otel.GetTextMapPropagator().Extract(c.Request.Context(), propagation.HeaderCarrier(c.Request.Header))
			ctx, span := observability.Tracer().Start(ctx, c.Request.Method, trace.WithSpanKind(trace.SpanKindServer))
			defer span.End()
			if id := span.SpanContext().TraceID(); id.IsValid() {
				ctx = logging.With(ctx, slog.String("trace_id", id.String()))
			}
			c.SetContext(ctx)
			err := next(c)
			if c.Route != nil {
				span.SetName(c.Route.Method + " " + c.Route.Path)
				span.SetAttributes(attribute.String("http.route", c.Route.Path))
			}
			if err != nil {
				span.SetStatus(codes.Error, err.Error())
			}
			return err
		}
	}
}

// Metrics counts requests and measures how long they take. Use it with After.
func Metrics(r prometheus.Registerer) func(*Context, int, time.Duration, error) {
	h := prometheus.NewHistogramVec(prometheus.HistogramOpts{Name: "http_request_seconds", Help: "Time to answer requests.",
		Buckets: []float64{.001, .0025, .005, .01, .025, .05, .1, .25, .5, 1, 2.5, 5, 10, 30}}, []string{"method", "route", "status"})
	r.MustRegister(h)
	return func(c *Context, status int, took time.Duration, _ error) {
		method, route := "other", "none" // callers must not be able to invent labels
		if c.Route != nil {
			method, route = c.Route.Method, c.Route.Path
		}
		h.WithLabelValues(method, route, strconv.Itoa(status)).Observe(took.Seconds())
	}
}
