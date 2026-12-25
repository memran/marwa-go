package router_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/memran/marwa-go/apperr"
	"github.com/memran/marwa-go/cache"
	"github.com/memran/marwa-go/router"
	"github.com/memran/marwa-go/security"
)

type input struct {
	ID    int      `path:"id" json:"-"`
	Limit *int     `query:"limit" json:"-" validate:"omitempty,max=10"`
	Name  string   `json:"name" validate:"required,max=5"`
	Tags  []string `json:"tags"`
}

type output struct {
	ID    int    `json:"id"`
	Name  string `json:"name"`
	Limit int    `json:"limit"`
}

func setup() (*router.Router, *[]string) {
	r := router.New(slog.New(slog.DiscardHandler))
	r.MaxBody = 200
	var order []string
	mark := func(s string) router.Middleware {
		return func(next router.Handler) router.Handler {
			return func(c *router.Context) error { order = append(order, s); return next(c) }
		}
	}
	r.Use(mark("global"))
	g := r.Group("/v1", router.With(mark("group")), router.Tag("things"))
	router.Handle(g, "PUT /things/{id}", func(c *router.Context, in input) (output, error) {
		out := output{ID: in.ID, Name: in.Name}
		if in.Limit != nil {
			out.Limit = *in.Limit
		}
		return out, nil
	}, router.With(mark("route")), router.Status(201), router.Summary("Change a thing"))
	router.Handle(g, "DELETE /things/{id}", func(*router.Context, router.None) (router.None, error) { return router.None{}, nil })
	r.Handle("GET /panic", func(*router.Context) error { panic("secret detail") }, router.Public())
	r.Handle("GET /fail", func(*router.Context) error { return errors.New("secret detail") })
	r.Handle("GET /conflict", func(*router.Context) error { return apperr.Conflict("taken") })
	return r, &order
}

func call(h http.Handler, method, path, body string, header ...string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	for i := 0; i < len(header); i += 2 {
		req.Header.Set(header[i], header[i+1])
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	return w
}

func TestRequests(t *testing.T) {
	r, order := setup()
	for _, c := range []struct {
		method, path, body string
		status             int
		want               string
	}{
		{"PUT", "/v1/things/7?limit=3", `{"name":"ann"}`, 201, `{"id":7,"name":"ann","limit":3}`},
		{"PUT", "/v1/things/x", `{"name":"ann"}`, 422, `"id":"must be a whole number"`},
		{"PUT", "/v1/things/7?limit=11", `{"name":"ann"}`, 422, `"limit":"must be at most 10"`},
		{"PUT", "/v1/things/7", `{"name":"annabel"}`, 422, `"name":"must be at most 5 characters"`},
		{"PUT", "/v1/things/7", `{"name":5}`, 422, `"name":"must not be a JSON number"`},
		{"PUT", "/v1/things/7", `{"nam":"ann"}`, 400, `there is no field \"nam\"`},
		{"PUT", "/v1/things/7", `{"name":"ann"} x`, 400, "data after"},
		{"PUT", "/v1/things/7", `{`, 400, "not valid JSON"},
		{"PUT", "/v1/things/7", "", 422, `"name":"is required"`},
		{"PUT", "/v1/things/7", `{"name":"` + strings.Repeat("a", 300) + `"}`, 413, "too_large"},
		{"DELETE", "/v1/things/7", "", 204, ""},
		{"POST", "/v1/things/7", "", 405, "method_not_allowed"},
		{"GET", "/nowhere", "", 404, "not_found"},
		{"GET", "/panic", "", 500, `"internal"`},
		{"GET", "/fail", "", 500, `"internal"`},
		{"GET", "/conflict", "", 409, "taken"},
	} {
		w := call(r, c.method, c.path, c.body)
		if w.Code != c.status || !strings.Contains(w.Body.String(), c.want) || strings.Contains(w.Body.String(), "secret detail") {
			t.Errorf("%s %s %s: %d %s", c.method, c.path, c.body, w.Code, w.Body)
		}
		if w.Code >= 400 && !strings.Contains(w.Body.String(), w.Header().Get("X-Request-ID")) {
			t.Error("no request ID in", w.Body)
		}
	}
	if got := strings.Join((*order)[:3], " "); got != "global group route" {
		t.Error(got)
	}
	if w := call(r, "PUT", "/v1/things/7", `{"name":"a"}`, "Content-Type", "text/plain"); w.Code != 415 {
		t.Error("a form of another website was accepted", w.Code)
	}
}

func TestMiddleware(t *testing.T) {
	r, _ := setup()
	r.Use(router.CORS([]string{"https://good"}), router.Limit(security.Limiter{Cache: cache.NewMemory(10)}, 2, time.Hour, func(c *router.Context) string { return c.IP().String() }))
	w := call(r, "OPTIONS", "/v1/things/7", "", "Origin", "https://good", "Access-Control-Request-Method", "PUT")
	if w.Code != 204 || w.Header().Get("Access-Control-Allow-Origin") != "https://good" {
		t.Error(w.Code, w.Header())
	}
	if w := call(r, "GET", "/conflict", "", "Origin", "https://bad"); w.Header().Get("Access-Control-Allow-Origin") != "" {
		t.Error("another origin was allowed")
	}
	last := 0
	for range 5 { // more than two windows can have
		w := call(r, "GET", "/conflict", "", "X-Forwarded-For", security.NewKey())
		if last = w.Code; last == 429 && w.Header().Get("Retry-After") == "" {
			t.Error("no Retry-After")
		}
	}
	if last != 429 {
		t.Error(last)
	}
}

func TestIP(t *testing.T) {
	for _, trust := range []bool{false, true} {
		r := router.New(slog.New(slog.DiscardHandler))
		r.TrustProxy = trust
		r.Handle("GET /", func(c *router.Context) error { return c.JSON(200, c.IP()) })
		got := strings.TrimSpace(call(r, "GET", "/", "", "X-Forwarded-For", "6.6.6.6, 1.2.3.4").Body.String())
		if want := map[bool]string{false: `"192.0.2.1"`, true: `"1.2.3.4"`}[trust]; got != want {
			t.Error(trust, got)
		}
	}
}

func TestStreamEndsWithServer(t *testing.T) {
	r := router.New(slog.New(slog.DiscardHandler))
	r.Handle("GET /live", func(c *router.Context) error {
		return c.Stream(func(ctx context.Context, send func(string, any) error) error {
			if err := send("tick", 1); err != nil {
				return err
			}
			<-ctx.Done()
			return ctx.Err()
		})
	})
	s := httptest.NewServer(r)
	defer s.Close()
	resp, err := http.Get(s.URL + "/live")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	time.AfterFunc(50*time.Millisecond, r.Close)
	if b, err := io.ReadAll(resp.Body); err != nil || string(b) != "event: tick\ndata: 1\n\n" {
		t.Error(string(b), err)
	}
}

func TestOpenAPI(t *testing.T) {
	r, _ := setup()
	b, err := json.Marshal(r.OpenAPI("test", "1"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"/v1/things/{id}"`, `"required":["name"]`, `"maxLength":5`, `"in":"query"`, `"201"`, `"204"`, `"security":[]`, `"maximum":10`} {
		if !strings.Contains(string(b), want) {
			t.Error("missing", want)
		}
	}
}
