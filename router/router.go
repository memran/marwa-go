// Package router is the HTTP layer: routes with typed handlers, middleware,
// one form of errors, and an OpenAPI document made from the routes.
//
//	api := r.Group("/api/v1")
//	router.Handle(api, "POST /notes", func(c *router.Context, in NewNote) (Note, error) {
//		...
//	}, router.Summary("Create a note"), router.Status(201))
//
// Handlers return errors. Those of package apperr reach the caller; all others
// are logged and answered with "internal error".
package router

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/memran/marwa-go/apperr"
	"github.com/memran/marwa-go/logging"
)

// Handler answers a request.
type Handler func(c *Context) error

// Middleware wraps handlers.
type Middleware func(next Handler) Handler

// Route is one operation.
type Route struct {
	Method, Path string
	Summary      string
	Tag          string            // groups routes in the documentation
	Success      int               // HTTP status
	Meta         map[string]string // for middleware and checks at the start
	In, Out      any               // examples of the types; nil if unknown

	handler    Handler
	middleware []Middleware
}

// Option describes or changes a route.
type Option func(*Route)

// Summary says what a route does, for the documentation.
func Summary(s string) Option { return func(r *Route) { r.Summary = s } }

// Tag groups routes in the documentation.
func Tag(s string) Option { return func(r *Route) { r.Tag = s } }

// Status is the HTTP status of success; the default is 200.
func Status(code int) Option { return func(r *Route) { r.Success = code } }

// Meta attaches a value to a route, which Context.Route shows.
func Meta(key, value string) Option { return func(r *Route) { r.Meta[key] = value } }

// Access is the Meta key that says who may use a route; the value "public"
// means everybody. Applications can check at the start that each route has it.
const Access = "access"

// Public marks a route that needs no credentials.
func Public() Option { return Meta(Access, "public") }

// With wraps a route in middleware. The first is the outermost.
func With(m ...Middleware) Option {
	return func(r *Route) { r.middleware = append(r.middleware, m...) }
}

// Group registers routes with a common prefix and common options.
type Group struct {
	router *Router
	prefix string
	opts   []Option
}

// Group makes a group within a group. Its options apply before those of the
// routes.
func (g *Group) Group(prefix string, opts ...Option) *Group {
	return &Group{g.router, g.prefix + prefix, append(slices.Clip(g.opts), opts...)}
}

// Handle registers a plain handler. pattern is like "GET /notes/{id}".
func (g *Group) Handle(pattern string, h Handler, opts ...Option) {
	method, path, ok := strings.Cut(pattern, " ")
	if !ok || !strings.HasPrefix(path, "/") {
		panic("router: the pattern " + strconv.Quote(pattern) + ` is not like "GET /path"`)
	}
	rt := &Route{Method: method, Path: g.prefix + path, Success: http.StatusOK, Meta: map[string]string{}, handler: h}
	for _, o := range append(slices.Clip(g.opts), opts...) {
		o(rt)
	}
	chained := chain(rt.handler, rt.middleware)
	g.router.routes = append(g.router.routes, rt)
	g.router.mux.HandleFunc(rt.Method+" "+rt.Path, func(_ http.ResponseWriter, r *http.Request) {
		c := r.Context().Value(contextKey{}).(*Context)
		c.Request, c.Route = r, rt // r has the path values
		c.err = chained(c)
	})
}

// None is for typed handlers without input or output.
type None struct{}

// Handle registers a typed handler. In is filled by Context.Bind; Out becomes
// JSON, or 204 No Content if it is None.
func Handle[In, Out any](g *Group, pattern string, f func(c *Context, in In) (Out, error), opts ...Option) {
	g.Handle(pattern, func(c *Context) error {
		var in In
		if err := c.Bind(&in); err != nil {
			return err
		}
		out, err := f(c, in)
		if err != nil {
			return err
		}
		if _, none := any(out).(None); none {
			c.Writer.WriteHeader(http.StatusNoContent)
			return nil
		}
		return c.JSON(c.Route.Success, out)
	}, append([]Option{func(r *Route) { r.In, r.Out = *new(In), *new(Out) }}, opts...)...)
}

// Router answers HTTP requests.
type Router struct {
	root *Group
	// Log gets errors that are not for the caller.
	Log *slog.Logger
	// TrustProxy takes the address and the protocol of the caller from the
	// headers of a proxy in front. Without a proxy anybody could forge them.
	TrustProxy bool
	// MaxBody limits the bodies of requests; the default is 1 MB.
	MaxBody int64
	// Explain, if set, may turn an error into one of package apperr.
	Explain func(error) error
	// Fallback, if set, answers requests to addresses without a route.
	Fallback Handler

	mux        *http.ServeMux
	routes     []*Route
	middleware []Middleware
	after      []func(c *Context, status int, took time.Duration, err error)
	once       sync.Once
	handler    Handler
	closing    chan struct{}
	closeOnce  sync.Once
}

// New creates a router.
func New(log *slog.Logger) *Router {
	r := &Router{Log: log, MaxBody: 1 << 20, mux: http.NewServeMux(), closing: make(chan struct{})}
	r.root = &Group{router: r}
	return r
}

// Group makes a group; see Group.Group. An empty prefix stands for the root.
func (r *Router) Group(prefix string, opts ...Option) *Group { return r.root.Group(prefix, opts...) }

// Handle registers a plain handler; see Group.Handle.
func (r *Router) Handle(pattern string, h Handler, opts ...Option) {
	r.root.Handle(pattern, h, opts...)
}

// Use adds middleware around every request, also those without a route. Call
// it before the first request.
func (r *Router) Use(m ...Middleware) { r.middleware = append(r.middleware, m...) }

// After adds a function that learns the outcome of every request.
func (r *Router) After(f func(c *Context, status int, took time.Duration, err error)) {
	r.after = append(r.after, f)
}

// Routes lists the routes.
func (r *Router) Routes() []*Route { return r.routes }

// Close ends streams, so that a server can shut down.
func (r *Router) Close() { r.closeOnce.Do(func() { close(r.closing) }) }

func chain(h Handler, list []Middleware) Handler {
	for _, m := range slices.Backward(list) {
		h = m(h)
	}
	return h
}

// ServeHTTP implements http.Handler.
func (r *Router) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	r.once.Do(func() { r.handler = chain(r.dispatch, r.middleware) })
	start := time.Now()
	id := req.Header.Get("X-Request-ID")
	if !r.TrustProxy || id == "" || len(id) > 100 {
		id = uuid.NewString()
	}
	rec := &recorder{ResponseWriter: w}
	c := &Context{Writer: rec, id: id, router: r}
	ctx := context.WithValue(req.Context(), contextKey{}, c)
	c.Request = req.WithContext(logging.With(ctx, slog.String("request_id", id)))
	h := w.Header()
	h.Set("X-Request-ID", id)
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Cache-Control", "no-store") // handlers can allow more

	err := r.safely(c)
	if err != nil {
		c.fail(err)
	}
	for _, f := range r.after {
		f(c, rec.Status(), time.Since(start), err)
	}
	if errors.Is(err, http.ErrAbortHandler) {
		panic(http.ErrAbortHandler) // breaks the connection off, as intended
	}
}

func (r *Router) safely(c *Context) (err error) {
	defer func() {
		if p := recover(); p == http.ErrAbortHandler {
			err = http.ErrAbortHandler
		} else if p != nil {
			err = fmt.Errorf("panic: %v\n%s", p, debug.Stack())
		}
	}()
	return r.handler(c)
}

// dispatch finds the route.
func (r *Router) dispatch(c *Context) error {
	h, pattern := r.mux.Handler(c.Request)
	if pattern == "" { // not found, method not allowed or a redirect to a cleaner path
		probe := &discard{header: http.Header{}}
		h.ServeHTTP(probe, c.Request)
		switch probe.status {
		case http.StatusNotFound:
			if r.Fallback != nil {
				return r.Fallback(c)
			}
			return apperr.NotFound("there is nothing at this address")
		case http.StatusMethodNotAllowed:
			c.Writer.Header().Set("Allow", probe.header.Get("Allow"))
			return apperr.New(http.StatusMethodNotAllowed, "method_not_allowed", "this address does not support %s", c.Request.Method)
		}
	}
	c.err = nil
	r.mux.ServeHTTP(c.Writer, c.Request)
	return c.err
}

type discard struct {
	header http.Header
	status int
}

func (d *discard) Header() http.Header         { return d.header }
func (d *discard) Write(b []byte) (int, error) { return len(b), nil }
func (d *discard) WriteHeader(code int)        { d.status = code }

// recorder remembers the status.
type recorder struct {
	http.ResponseWriter
	status int
}

func (r *recorder) Status() int {
	if r.status == 0 {
		return http.StatusOK
	}
	return r.status
}

func (r *recorder) WriteHeader(code int) {
	if r.status == 0 && code >= 200 {
		r.status = code
	}
	r.ResponseWriter.WriteHeader(code)
}

func (r *recorder) Write(b []byte) (int, error) {
	if r.status == 0 {
		r.status = http.StatusOK
	}
	return r.ResponseWriter.Write(b)
}

// Unwrap is for http.ResponseController.
func (r *recorder) Unwrap() http.ResponseWriter { return r.ResponseWriter }
