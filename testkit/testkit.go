// Package testkit helps to test applications: a database for each test, an
// application in the process, and a client for its API.
package testkit

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/memran/marwa-go/app"
	"github.com/memran/marwa-go/config"
	"github.com/memran/marwa-go/security"
)

// Service returns the address of a test service from a variable such as
// TEST_DATABASE_URL. Without it the test is skipped, or fails if TEST_ALL is
// set, so that nobody takes skipped tests for passed ones.
func Service(t testing.TB, name string) string {
	t.Helper()
	v := os.Getenv(name)
	if v == "" && os.Getenv("TEST_ALL") != "" {
		t.Fatalf("%s is not set", name)
	}
	if v == "" {
		t.Skipf("%s is not set", name)
	}
	return v
}

// Database creates an empty database for a test and returns its URL. It
// belongs to a role without special rights, as in production, so that row
// level security applies. The server is that of TEST_DATABASE_URL, whose user
// has to be a superuser.
func Database(t testing.TB) string {
	t.Helper()
	server := Service(t, "TEST_DATABASE_URL")
	ctx := context.Background()
	admin, err := pgx.Connect(ctx, server)
	if err != nil {
		t.Fatal(err)
	}
	b := make([]byte, 0, 20)
	b = append(b, "test_"...)
	b = append(b, strings.ToLower(security.NewKey()[:12])...)
	name := string(b)
	for _, sql := range []string{`CREATE ROLE ` + name + ` LOGIN PASSWORD 'test'`, `CREATE DATABASE ` + name + ` OWNER ` + name} {
		if _, err := admin.Exec(ctx, sql); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() {
		defer admin.Close(ctx)
		for _, sql := range []string{`DROP DATABASE ` + name + ` WITH (FORCE)`, `DROP ROLE ` + name} {
			if _, err := admin.Exec(ctx, sql); err != nil {
				t.Log(err)
			}
		}
	})
	u, err := url.Parse(server)
	if err != nil {
		t.Fatal(err)
	}
	u.User, u.Path = url.UserPassword(name, "test"), "/"+name
	return u.String()
}

// App is an application under test.
type App struct {
	*app.App
	t      testing.TB
	Server *httptest.Server
}

// New starts an application with the given settings. It has no database unless
// env has a DATABASE_URL; see Database. Jobs run only when RunJobs is called.
func New(t testing.TB, env map[string]string, modules ...app.Module) *App {
	t.Helper()
	settings := map[string]string{"APP_ENV": "test", "STORAGE_DIR": t.TempDir(), "RATE_LIMIT": "0", "DATABASE_MAX_CONNS": "4", "SECRETS_KEY": security.NewKey()}
	for k, v := range env {
		settings[k] = v
	}
	ctx, cancel := context.WithCancel(context.Background())
	log := slog.New(slog.NewTextHandler(t.Output(), &slog.HandlerOptions{Level: slog.LevelWarn}))
	a, err := app.New(ctx, modules, app.WithLog(log), app.WithEnv(config.Loader{Lookup: func(name string) (string, bool) { v, ok := settings[name]; return v, ok }}))
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	s := httptest.NewServer(a.Router)
	t.Cleanup(func() {
		a.Router.Close()
		s.Close()
		cancel()
		a.Close()
	})
	if err := a.Boot(ctx); err != nil {
		t.Fatal(err)
	}
	return &App{a, t, s}
}

// RunJobs runs the jobs that are due, also those that they enqueue.
func (a *App) RunJobs() int {
	a.t.Helper()
	n, err := a.Queue.Drain(context.Background())
	if err != nil {
		a.t.Fatal(err)
	}
	return n
}

// Client returns a client with cookies of its own.
func (a *App) Client() *Client {
	jar, _ := cookiejar.New(nil)
	return &Client{t: a.t, base: a.Server.URL, http: &http.Client{Jar: jar}}
}

// Client calls an API.
type Client struct {
	t    testing.TB
	base string
	http *http.Client
	// Token, if set, is sent as a bearer token.
	Token string
}

// Response is an answer that was read completely.
type Response struct {
	t      testing.TB
	call   string
	Code   int
	Header http.Header
	Body   []byte
}

// Do sends a request. A body that is not nil becomes JSON.
func (c *Client) Do(method, path string, body any) *Response {
	c.t.Helper()
	var r io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			c.t.Fatal(err)
		}
		r = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, c.base+path, r)
	if err != nil {
		c.t.Fatal(err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if c.Token != "" {
		req.Header.Set("Authorization", "Bearer "+c.Token)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		c.t.Fatal(err)
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		c.t.Fatal(err)
	}
	return &Response{c.t, method + " " + path, resp.StatusCode, resp.Header, b}
}

func (c *Client) Get(path string) *Response { c.t.Helper(); return c.Do("GET", path, nil) }
func (c *Client) Post(path string, body any) *Response {
	c.t.Helper()
	return c.Do("POST", path, body)
}
func (c *Client) Put(path string, body any) *Response { c.t.Helper(); return c.Do("PUT", path, body) }
func (c *Client) Delete(path string) *Response        { c.t.Helper(); return c.Do("DELETE", path, nil) }

// Want ends the test if the answer has another status.
func (r *Response) Want(code int) *Response {
	r.t.Helper()
	if r.Code != code {
		r.t.Fatalf("%s: got status %d, want %d: %s", r.call, r.Code, code, r.Body)
	}
	return r
}

// JSON reads the answer into v.
func (r *Response) JSON(v any) *Response {
	r.t.Helper()
	if err := json.Unmarshal(r.Body, v); err != nil {
		r.t.Fatalf("%s: %v: %s", r.call, err, r.Body)
	}
	return r
}

// Error returns the code and the message of an error.
func (r *Response) Error() (code, message string) {
	r.t.Helper()
	var p struct {
		Error struct{ Code, Message string }
	}
	r.JSON(&p)
	return p.Error.Code, p.Error.Message
}
