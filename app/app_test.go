package app_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"os/exec"
	"strings"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"

	"github.com/memran/marwa-go/app"
	"github.com/memran/marwa-go/config"
	"github.com/memran/marwa-go/router"
	"github.com/memran/marwa-go/testkit"
)

func freeAddr(t *testing.T) string {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().String()
}

type part struct {
	files   fstest.MapFS
	inside  chan struct{}
	stopped atomic.Bool
	fail    error
}

func (*part) Name() string        { return "part" }
func (p *part) Migrations() fs.FS { return p.files }
func (p *part) Commands() []app.Command {
	return []app.Command{{Name: "hello", Run: func(_ context.Context, _ *app.App, args []string) error { return errors.New("hello " + args[0]) }}}
}
func (p *part) Register(a *app.App) error {
	a.Router.Handle("GET /slow", func(c *router.Context) error {
		close(p.inside)
		time.Sleep(400 * time.Millisecond)
		return c.JSON(200, "finished")
	}, router.Public())
	return nil
}
func (p *part) Run(ctx context.Context) error {
	if p.fail != nil {
		return p.fail
	}
	<-ctx.Done()
	return nil
}
func (p *part) Stop(context.Context) error { p.stopped.Store(true); return nil }

func options(t *testing.T, env map[string]string) []app.Option {
	env["STORAGE_DIR"] = t.TempDir()
	env["APP_ENV"] = "test"
	return []app.Option{app.WithLog(slog.New(slog.DiscardHandler)), app.WithEnv(config.Loader{Lookup: func(n string) (string, bool) { v, ok := env[n]; return v, ok }})}
}

func TestStopFinishesRequests(t *testing.T) {
	t.Parallel()
	p := &part{inside: make(chan struct{})}
	web, admin := freeAddr(t), freeAddr(t)
	o := options(t, map[string]string{"HTTP_ADDR": web, "ADMIN_ADDR": admin})
	ctx, stop := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- app.Execute(ctx, nil, io.Discard, []app.Module{p}, o...) }()
	for i := 0; app.Execute(ctx, []string{"health"}, io.Discard, nil, o...) != nil; i++ {
		if i > 100 {
			t.Fatal("does not start")
		}
		time.Sleep(20 * time.Millisecond)
	}
	for path, want := range map[string]string{"/readyz": `"ready":true`, "/metrics": "go_goroutines"} {
		r, err := http.Get("http://" + admin + path)
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(r.Body)
		r.Body.Close()
		if !strings.Contains(string(b), want) {
			t.Error(path, string(b))
		}
	}
	go func() { <-p.inside; stop() }()
	r, err := http.Get("http://" + web + "/slow")
	if err != nil {
		t.Fatal("a running request was cut off:", err)
	}
	defer r.Body.Close()
	if b, _ := io.ReadAll(r.Body); string(b) != "\"finished\"\n" {
		t.Error(string(b))
	}
	if err := <-done; err != nil || !p.stopped.Load() {
		t.Error(err, p.stopped.Load())
	}
}

func TestFailingRunnerStopsApplication(t *testing.T) {
	t.Parallel()
	p := &part{fail: errors.New("broken")}
	err := app.Execute(t.Context(), []string{"serve", "-only", "worker"}, io.Discard, []app.Module{p}, options(t, map[string]string{"ADMIN_ADDR": freeAddr(t)})...)
	if err == nil || !strings.Contains(err.Error(), "module part: broken") || !p.stopped.Load() {
		t.Error(err)
	}
}

func TestMigrationsAndCommands(t *testing.T) {
	t.Parallel()
	url := testkit.Database(t)
	p := &part{files: fstest.MapFS{"0002_b.sql": {Data: []byte("ALTER TABLE things ADD name text;")}, "0001_a.sql": {Data: []byte("CREATE TABLE things (id int);\r\n")}}}
	run := func(env map[string]string, args ...string) (string, error) {
		env["DATABASE_URL"] = url
		var out bytes.Buffer
		err := app.Execute(t.Context(), args, &out, []app.Module{p}, options(t, env)...)
		return out.String(), err
	}
	if _, err := run(map[string]string{"AUTO_MIGRATE": "false"}, "hello", "x"); err == nil || !strings.Contains(err.Error(), "pending") {
		t.Error("started without its migrations:", err)
	}
	if out, err := run(map[string]string{}, "migrate", "-status"); err != nil || strings.Count(out, "pending") != 4 {
		t.Error(out, err)
	}
	for range 2 {
		if _, err := run(map[string]string{}, "migrate"); err != nil {
			t.Fatal(err)
		}
	}
	if out, err := run(map[string]string{}, "migrate", "-status"); err != nil || strings.Contains(out, "pending") {
		t.Error(out, err)
	}
	if _, err := run(map[string]string{"AUTO_MIGRATE": "false"}, "hello", "world"); err == nil || err.Error() != "hello world" {
		t.Error(err)
	}
	p.files["0001_a.sql"] = &fstest.MapFile{Data: []byte("CREATE TABLE things (id int);\n")}
	if _, err := run(map[string]string{}, "migrate"); err != nil {
		t.Error("other line ends count as a change:", err)
	}
	p.files["0001_a.sql"] = &fstest.MapFile{Data: []byte("CREATE TABLE things (id bigint);\n")}
	if _, err := run(map[string]string{}, "migrate"); err == nil {
		t.Error("a changed migration was not noticed")
	}
	if out, err := run(map[string]string{}, "config"); err != nil || strings.Contains(out, "postgres://") {
		t.Error("config shows the database password", err)
	}
	if _, err := run(map[string]string{}, "nonsense"); err == nil {
		t.Error("an unknown command was accepted")
	}
}

func TestProductionNeedsKey(t *testing.T) {
	env := map[string]string{"APP_ENV": "production"}
	_, err := app.New(t.Context(), nil, app.WithEnv(config.Loader{Lookup: func(n string) (string, bool) { v, ok := env[n]; return v, ok }}))
	if err == nil || !strings.Contains(err.Error(), "SECRETS_KEY") {
		t.Error(err)
	}
}

// The core must stay usable without the SaaS kit.
func TestCoreDoesNotImportSaaS(t *testing.T) {
	out, err := exec.Command("go", "list", "-deps", "github.com/memran/marwa-go/app", "github.com/memran/marwa-go/testkit").Output()
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(out), "marwa-go/saas") {
		t.Error("a core package imports the SaaS kit")
	}
}
