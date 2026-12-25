package app

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"text/tabwriter"

	"github.com/memran/marwa-go/config"
	"github.com/memran/marwa-go/database"
	"github.com/memran/marwa-go/observability"
	"github.com/memran/marwa-go/router"
)

// Main runs an application by its command line and exits. Without a command it
// serves; "help" lists the commands.
func Main(modules ...Module) {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	err := Execute(ctx, os.Args[1:], os.Stdout, modules)
	stop()
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

const help = `Commands:
  serve [-only web|worker]  answer requests and run jobs (the default)
  migrate [-status]         apply pending migrations, or list all
  routes                    list the routes
  openapi                   print the description of the API
  config                    list the settings
  jobs [-retry ID]          list the jobs that were given up, or repeat one
  schedule [-run NAME]      list the scheduled tasks, or run one now
  health                    ask a running instance whether it is alive`

// Execute runs one command.
func Execute(ctx context.Context, args []string, out io.Writer, modules []Module, opts ...Option) error {
	name := "serve"
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		name, args = args[0], args[1:]
	}
	flags := flag.NewFlagSet(name, flag.ContinueOnError)
	flags.SetOutput(out)
	only := flags.String("only", "", "web or worker")
	status := flags.Bool("status", false, "only list the migrations")
	retry := flags.Int64("retry", 0, "ID of a job")
	run := flags.String("run", "", "name of a task")

	var custom []Command
	for _, m := range modules {
		if c, ok := m.(Commander); ok {
			custom = append(custom, c.Commands()...)
		}
	}
	for _, c := range custom {
		if c.Name == name {
			return with(ctx, modules, opts, func(a *App) error {
				if err := a.Boot(ctx); err != nil {
					return err
				}
				return c.Run(ctx, a, args)
			})
		}
	}
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	table := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	defer table.Flush()

	switch name {
	case "help":
		fmt.Fprintln(out, help)
		for _, c := range custom {
			fmt.Fprintf(out, "  %-24s  %s\n", c.Name, c.About)
		}
		return nil
	case "serve":
		roles := Roles{Web: *only != "worker", Worker: *only != "web"}
		if *only != "" && *only != "web" && *only != "worker" {
			return errors.New("-only must be web or worker")
		}
		a, err := New(ctx, modules, opts...)
		if err != nil {
			return err
		}
		return a.Run(ctx, roles)
	case "health": // needs no infrastructure
		a := &App{env: config.Loader{DotEnv: ".env"}}
		for _, o := range opts {
			o(a)
		}
		if err := a.LoadConfig(&a.Config); err != nil {
			return err
		}
		return observability.CheckHealth(a.Config.AdminAddr)
	case "migrate", "routes", "openapi", "config", "jobs", "schedule":
	default:
		return fmt.Errorf("there is no command %q; try help", name)
	}
	return with(ctx, modules, opts, func(a *App) error {
		switch name {
		case "migrate":
			if a.DB == nil {
				return errors.New("DATABASE_URL is not set")
			}
			if !*status {
				return a.Migrate(ctx)
			}
			list, err := database.Migrations(ctx, a.DB, a.Sources())
			for _, m := range list {
				at := "pending"
				if m.AppliedAt != nil {
					at = m.AppliedAt.Format("2006-01-02 15:04:05")
				}
				fmt.Fprintf(table, "%s\t%s\t%s\n", m.Module, m.Name, at)
			}
			return err
		case "routes":
			for _, r := range a.Router.Routes() {
				fmt.Fprintf(table, "%s\t%s\t%s\t%s\n", r.Method, r.Path, r.Meta[router.Access], r.Summary)
			}
		case "openapi":
			e := json.NewEncoder(out)
			e.SetIndent("", "  ")
			return e.Encode(a.Router.OpenAPI(a.Config.Name, a.Config.Version))
		case "config":
			for _, s := range config.Describe(&a.Config) {
				fmt.Fprintf(table, "%s\t%s\t%s\n", s.Name, s.Value, s.About)
			}
		case "jobs":
			if *retry != 0 {
				ok, err := a.Queue.Driver().Revive(ctx, *retry)
				if err == nil && !ok {
					err = errors.New("no job with this ID was given up")
				}
				return err
			}
			list, err := a.Queue.Driver().Dead(ctx, 100)
			for _, j := range list {
				reason, _, _ := strings.Cut(j.LastError, "\n")
				fmt.Fprintf(table, "%s\t%s\t%s\t%s\n", strconv.FormatInt(j.ID, 10), j.Kind, j.DeadAt.Format("2006-01-02 15:04:05"), reason)
			}
			return err
		case "schedule":
			if *run != "" {
				return a.Scheduler.RunNow(ctx, *run)
			}
			for _, t := range a.Scheduler.Tasks() {
				fmt.Fprintf(table, "%s\t%s\n", t[0], t[1])
			}
		}
		return nil
	})
}

func with(ctx context.Context, modules []Module, opts []Option, f func(*App) error) error {
	a, err := New(ctx, modules, opts...)
	if err != nil {
		return err
	}
	defer a.Close()
	return f(a)
}
