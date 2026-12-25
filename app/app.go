// Package app puts the parts of the framework together and runs them.
//
//	func main() { app.Main(notes.New()) }
//
// A module is anything with a name. What else it does is up to the interfaces
// Registrar, Migrator, Booter, Runner, Stopper and Commander.
package app

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"time"
	_ "time/tzdata" // containers often have none

	"github.com/nats-io/nats.go"
	"github.com/prometheus/client_golang/prometheus"

	"github.com/memran/marwa-go/cache"
	"github.com/memran/marwa-go/config"
	"github.com/memran/marwa-go/database"
	"github.com/memran/marwa-go/events"
	"github.com/memran/marwa-go/logging"
	"github.com/memran/marwa-go/module"
	"github.com/memran/marwa-go/observability"
	"github.com/memran/marwa-go/queue"
	"github.com/memran/marwa-go/router"
	"github.com/memran/marwa-go/scheduler"
	"github.com/memran/marwa-go/security"
	"github.com/memran/marwa-go/storage"
)

// Module is a part of an application.
type Module = module.Module

// Registrar adds routes, jobs, tasks, subscribers and services. It must not
// use the database, which may not be migrated yet.
type Registrar interface{ Register(a *App) error }

// Migrator has migrations: files NAME.sql, applied by name.
type Migrator interface{ Migrations() fs.FS }

// Booter prepares and checks things once everything is registered and migrated.
type Booter interface {
	Boot(ctx context.Context, a *App) error
}

// Runner works in the background until ctx ends. An error stops the application.
type Runner interface {
	Run(ctx context.Context) error
}

// Stopper cleans up. The infrastructure still works.
type Stopper interface {
	Stop(ctx context.Context) error
}

// Commander adds commands to the binary.
type Commander interface{ Commands() []Command }

// Command is run as: binary NAME ARGS. The application is migrated and booted.
type Command struct {
	Name, About string
	Run         func(ctx context.Context, a *App, args []string) error
}

// App is an application.
type App struct {
	Config    Config
	Log       *slog.Logger
	Router    *router.Router
	DB        *database.DB // nil without DATABASE_URL
	Cache     cache.Cache
	Events    *events.Bus
	NATS      *nats.Conn // nil without NATS_URL; for uses beyond events, such as JetStream
	Queue     *queue.Queue
	Scheduler *scheduler.Scheduler
	Storage   storage.Storage
	Sealer    *security.Sealer
	Limiter   security.Limiter
	Metrics   *prometheus.Registry
	Health    *observability.Health
	Modules   *module.Registry

	services map[reflect.Type]any
	refresh  func(ctx context.Context) // updates metrics
	close    []func()
	env      config.Loader
}

// Option changes how New works.
type Option func(*App)

// WithEnv replaces where LoadConfig reads, for tests and external stores of
// secrets; see config.Loader.
func WithEnv(l config.Loader) Option { return func(a *App) { a.env = l } }

// WithLog replaces the logger.
func WithLog(l *slog.Logger) Option { return func(a *App) { a.Log = l } }

// LoadConfig fills the settings of a module from where the application has its
// own.
func (a *App) LoadConfig(target any) error { return a.env.Load(context.Background(), target) }

// Provide offers a service to other modules, by its type.
func Provide[T any](a *App, service T) { a.services[reflect.TypeFor[T]()] = service }

// Use returns a service of another module. A module that uses it in Register
// names the other one in DependsOn.
func Use[T any](a *App) T {
	s, ok := a.services[reflect.TypeFor[T]()].(T)
	if !ok {
		panic(fmt.Sprintf("app: no module provides %s; is it registered, and named in DependsOn?", reflect.TypeFor[T]()))
	}
	return s
}

// New reads the configuration, connects to the infrastructure and registers
// the modules. Close the application if you do not Run it.
func New(ctx context.Context, modules []Module, opts ...Option) (_ *App, err error) {
	a := &App{services: map[reflect.Type]any{}, Health: &observability.Health{}, Metrics: observability.NewRegistry(), env: config.Loader{DotEnv: ".env"}}
	for _, o := range opts {
		o(a)
	}
	defer func() {
		if err != nil {
			a.Close()
		}
	}()
	c := &a.Config
	if err := a.env.Load(ctx, c); err != nil {
		return nil, err
	}
	if err := c.check(); err != nil {
		return nil, err
	}
	if a.Modules, err = module.NewRegistry(modules...); err != nil {
		return nil, err
	}
	if a.Log == nil {
		if c.LogFormat == "" {
			c.LogFormat = "text"
			if c.Production() {
				c.LogFormat = "json"
			}
		}
		if a.Log, err = logging.New(logging.Options{Level: c.LogLevel, Format: c.LogFormat}); err != nil {
			return nil, err
		}
		slog.SetDefault(a.Log)
	}
	if err := a.connect(ctx); err != nil {
		return nil, err
	}
	a.routes()
	for _, m := range a.Modules.All() {
		if r, ok := m.(Registrar); ok {
			if err := r.Register(a); err != nil {
				return nil, fmt.Errorf("module %s: %w", m.Name(), err)
			}
		}
	}
	return a, nil
}

// connect opens the infrastructure.
func (a *App) connect(ctx context.Context) (err error) {
	c := a.Config
	if c.SecretsKey == "" {
		c.SecretsKey = security.NewKey()
		if c.Env == "development" {
			a.Log.Warn("SECRETS_KEY is not set: stored secrets cannot be read after a restart")
		}
	}
	if a.Sealer, err = security.NewSealer(c.SecretsKey); err != nil {
		return err
	}
	if c.TraceEndpoint != "" {
		stop, err := observability.StartTracing(ctx, c.Name, strings.TrimSuffix(c.TraceEndpoint, "/"), c.TraceShare)
		if err != nil {
			return err
		}
		a.close = append(a.close, func() {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			if err := stop(ctx); err != nil {
				a.Log.Warn("traces not sent", "error", err)
			}
		})
	}
	var jobs queue.Driver = queue.NewMemory()
	var claimer scheduler.Claimer = scheduler.Alone{}
	if c.DatabaseURL != "" {
		o := database.Options{URL: c.DatabaseURL, MaxConns: c.DatabaseMaxConns, Name: c.Name, Wait: 30 * time.Second}
		if c.TraceEndpoint != "" {
			o.Tracer = observability.QueryTracer{}
		}
		if a.DB, err = database.Open(ctx, o); err != nil {
			return err
		}
		a.close = append(a.close, a.DB.Close)
		a.Health.Add("database", a.DB.Ping)
		jobs, claimer = queue.Postgres{DB: a.DB}, scheduler.Postgres{DB: a.DB}
	}
	a.Queue = queue.New(jobs, a.Log)
	a.jobMetrics()
	zone, err := time.LoadLocation(c.TimeZone)
	if err != nil {
		return fmt.Errorf("TIME_ZONE: %w", err)
	}
	a.Scheduler = scheduler.New(claimer, a.Log, zone)

	a.Cache = cache.NewMemory(100_000)
	if c.ValkeyAddr != "" {
		if a.Cache, err = cache.OpenValkey(cache.ValkeyOptions{Addresses: c.ValkeyAddr, Sentinel: c.ValkeySentinel, Password: c.ValkeyPassword, Prefix: c.Name + ":"}); err != nil {
			return err
		}
	}
	a.close = append(a.close, a.Cache.Close)
	a.Limiter = security.Limiter{Cache: a.Cache}

	var transport events.Transport = &events.Local{}
	if c.NATSURL != "" {
		n, err := events.OpenNATS(c.NATSURL, c.NATSToken, c.Name, c.Name)
		if err != nil {
			return err
		}
		transport, a.NATS = n, n.Conn
		a.Health.Watch("nats", n.Ping)
	}
	if a.Events, err = events.New(transport, a.Queue, a.Log); err != nil {
		return err
	}
	a.close = append(a.close, a.Events.Close)

	if c.S3Bucket != "" {
		a.Storage, err = storage.OpenS3(storage.S3Options{Endpoint: c.S3Endpoint, Region: c.S3Region, Bucket: c.S3Bucket, AccessKey: c.S3AccessKey, SecretKey: c.S3SecretKey})
	} else {
		local, err := storage.OpenLocal(c.StorageDir, c.URL+"/files", a.Sealer.Derive("storage links"))
		if err != nil {
			return err
		}
		a.Storage, a.close = local, append(a.close, local.Close)
	}
	if err != nil {
		return err
	}
	a.Health.Watch("cache", a.Cache.Ping) // limits and Remember work without it
	return nil
}

func (a *App) jobMetrics() {
	took := prometheus.NewHistogramVec(prometheus.HistogramOpts{Name: "job_seconds", Help: "Time of attempts to run jobs.",
		Buckets: []float64{.005, .025, .1, .5, 1, 5, 15, 60, 300}}, []string{"kind", "result"})
	depth := prometheus.NewGaugeVec(prometheus.GaugeOpts{Name: "jobs", Help: "Jobs that are waiting or were given up."}, []string{"state"})
	lag := prometheus.NewGauge(prometheus.GaugeOpts{Name: "jobs_lag_seconds", Help: "How long the oldest due job has been waiting."})
	a.Metrics.MustRegister(took, depth, lag)
	a.Queue.Observe = func(kind, result string, d time.Duration) { took.WithLabelValues(kind, result).Observe(d.Seconds()) }
	a.refresh = func(ctx context.Context) {
		s, err := a.Queue.Driver().Stats(ctx)
		if err != nil {
			return // the health check of the database tells
		}
		depth.WithLabelValues("waiting").Set(float64(s.Waiting))
		depth.WithLabelValues("dead").Set(float64(s.Dead))
		lag.Set(s.Lag.Seconds())
	}
}

func (a *App) routes() {
	c, r := a.Config, router.New(a.Log)
	a.Router = r
	r.TrustProxy, r.Explain = c.TrustProxy, database.Explain
	r.After(router.AccessLog(a.Log))
	r.After(router.Metrics(a.Metrics))
	r.Use(router.Trace())
	if len(c.CORSOrigins) > 0 {
		r.Use(router.CORS(c.CORSOrigins))
	}
	if c.RateLimit > 0 {
		r.Use(router.Limit(a.Limiter, c.RateLimit, time.Minute, func(c *router.Context) string { return "ip:" + c.IP().String() }))
	}
	r.Handle("GET /openapi.json", func(ctx *router.Context) error {
		return ctx.JSON(http.StatusOK, r.OpenAPI(c.Name, c.Version))
	}, router.Public(), router.Summary("Describe the API"), router.Tag("system"))
	if local, ok := a.Storage.(*storage.Local); ok {
		r.Handle("GET /files/{key...}", func(c *router.Context) error { return local.Serve(c.Writer, c.Request, c.Param("key")) },
			router.Public(), router.Summary("Download a file with a signed link"), router.Tag("system"))
	}
}

// Sources lists the migrations of the framework and of the modules.
func (a *App) Sources() []database.Source {
	list := []database.Source{{Module: "marwa.queue", Files: queue.Migrations}, {Module: "marwa.scheduler", Files: scheduler.Migrations}}
	for _, m := range a.Modules.All() {
		if g, ok := m.(Migrator); ok {
			list = append(list, database.Source{Module: m.Name(), Files: g.Migrations()})
		}
	}
	return list
}

// Migrate applies pending migrations.
func (a *App) Migrate(ctx context.Context) error {
	if a.DB == nil {
		return nil
	}
	applied, err := a.DB.Migrate(ctx, a.Sources())
	for _, m := range applied {
		a.Log.Info("migration applied", "module", m.Module, "name", m.Name)
	}
	return err
}

// Boot migrates the database, or checks that somebody has, and boots the
// modules.
func (a *App) Boot(ctx context.Context) error {
	if a.Config.AutoMigrate {
		if err := a.Migrate(ctx); err != nil {
			return err
		}
	} else if a.DB != nil {
		list, err := database.Migrations(ctx, a.DB, a.Sources())
		if err != nil {
			return err
		}
		if i := slices.IndexFunc(list, func(m database.Migration) bool { return m.AppliedAt == nil }); i >= 0 {
			return fmt.Errorf("the migration %s/%s is pending; run the command migrate first", list[i].Module, list[i].Name)
		}
	}
	for _, m := range a.Modules.All() {
		if b, ok := m.(Booter); ok {
			if err := b.Boot(ctx, a); err != nil {
				return fmt.Errorf("module %s: %w", m.Name(), err)
			}
		}
	}
	return nil
}

// Roles tell what an instance does.
type Roles struct {
	Web    bool // answers requests
	Worker bool // runs jobs, scheduled tasks and the runners of modules
}

// Run boots and works until ctx ends or something fails. It then stops in an
// order that loses nothing: load balancers learn of it, running requests end,
// running jobs end, modules clean up.
func (a *App) Run(ctx context.Context, roles Roles) error {
	defer a.Close()
	if err := a.Boot(ctx); err != nil {
		return err
	}
	ctx, fail := context.WithCancelCause(ctx)
	defer fail(nil)
	admin, err := a.listen(a.Config.AdminAddr, observability.Handler(a.Metrics, a.Health, a.Config.Profiler), fail)
	if err != nil {
		return err
	}
	defer admin.Close()
	var web *http.Server
	if roles.Web {
		if web, err = a.listen(a.Config.HTTPAddr, a.Router, fail); err != nil {
			return err
		}
	}

	// Background work goes on while requests end, because they may need it.
	work, stop := context.WithCancel(context.WithoutCancel(ctx))
	defer stop()
	running := 0
	done := make(chan error)
	start := func(name string, f func(context.Context) error) {
		running++
		go func() {
			err := f(work)
			if err != nil {
				err = fmt.Errorf("%s: %w", name, err)
				fail(err)
			}
			done <- err
		}()
	}
	if roles.Worker {
		start("queue", func(ctx context.Context) error {
			return a.Queue.Run(ctx, a.Config.QueueConcurrency, a.Config.ShutdownTimeout)
		})
		start("scheduler", a.Scheduler.Run)
		for _, m := range a.Modules.All() {
			if r, ok := m.(Runner); ok {
				start("module "+m.Name(), r.Run)
			}
		}
	}
	start("metrics", func(ctx context.Context) error {
		for ctx.Err() == nil {
			a.refresh(ctx)
			select {
			case <-ctx.Done():
			case <-time.After(15 * time.Second):
			}
		}
		return nil
	})
	a.Log.Info("started", "name", a.Config.Name, "version", a.Config.Version, "env", a.Config.Env, "web", roles.Web, "worker", roles.Worker, "http", a.Config.HTTPAddr)

	<-ctx.Done()
	err = context.Cause(ctx)
	if errors.Is(err, context.Canceled) {
		err = nil // asked to stop
	}
	a.Log.Info("stopping")
	a.Health.Drain()
	a.Router.Close()
	if web != nil {
		limit, cancel := context.WithTimeout(context.Background(), a.Config.ShutdownTimeout)
		if e := web.Shutdown(limit); e != nil {
			a.Log.Warn("some requests were cut off", "error", e)
			web.Close()
		}
		cancel()
	}
	stop()
	for range running {
		<-done
	}
	limit, cancel := context.WithTimeout(context.Background(), a.Config.ShutdownTimeout)
	defer cancel()
	for _, m := range slices.Backward(a.Modules.All()) {
		if s, ok := m.(Stopper); ok {
			if e := s.Stop(limit); e != nil {
				err = errors.Join(err, fmt.Errorf("module %s: %w", m.Name(), e))
			}
		}
	}
	a.Log.Info("stopped")
	return err
}

func (a *App) listen(addr string, h http.Handler, fail func(error)) (*http.Server, error) {
	l, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, err
	}
	s := &http.Server{Handler: h, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: time.Minute, IdleTimeout: 2 * time.Minute,
		WriteTimeout: a.Config.RequestTimeout + 30*time.Second, ErrorLog: slog.NewLogLogger(a.Log.Handler(), slog.LevelWarn)}
	go func() {
		if err := s.Serve(l); !errors.Is(err, http.ErrServerClosed) {
			fail(err)
		}
	}()
	return s, nil
}

// Close disconnects from the infrastructure.
func (a *App) Close() {
	for _, f := range slices.Backward(a.close) {
		f()
	}
	a.close = nil
}
