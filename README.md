# Marwa Go framework

A foundation for Go applications, and a SaaS Starter Kit on top of it. It is made from what VoicePulse and the SMS platform had in common, without anything about calls or messages.

- **Core**: 17 modules that know nothing about SaaS. A test makes sure of it.
- **SaaS Starter Kit** (`saas/`): accounts, organizations, roles, API keys, plans, webhooks, mail and an audit log.
- **`marwa`**: a command that creates projects, modules and pages.

It needs Go 1.27, Node 22.17 or later to build the web interface, and PostgreSQL for everything that has to last. Valkey, NATS and S3 are optional: without them, the same code works in memory and on the disk.

## Start

```sh
go install github.com/memran/marwa-go/cmd/marwa@main
marwa new shop -saas              # or without -saas
cd shop
npm --prefix web ci && npm --prefix web run build   # the web interface, with -saas
docker compose -f compose.dev.yml up -d
go run .                          # http://localhost:8080
marwa make:module projects        # table, API, permissions, page and test
```

To work on the framework itself, clone it and run `go install ./cmd/marwa` there. Projects made with that command use your copy, through a `replace` line in `go.mod`, so they see each change at once.

## A module

Everything is a module: a type with a name, and any of the methods below. `app.Main` does the rest.

| Method | When |
|---|---|
| `Register(a *app.App) error` | at the start: add routes, jobs, tasks, subscribers, services |
| `Migrations() fs.FS` | has SQL files, applied in the order of their names |
| `DependsOn() []string` | needs other modules, which are registered first |
| `Boot(ctx, a) error` | after all are registered and migrated |
| `Run(ctx) error` | works in the background until `ctx` ends |
| `Stop(ctx) error` | cleans up |
| `Commands() []app.Command` | adds commands to the binary |

```go
func (m *Module) Register(a *app.App) error {
	g := a.Router.Group("/api/v1", router.Tag("orders"))
	router.Handle(g, "POST /orders", m.create, accounts.Require("orders.write"), router.Status(201))

	queue.Handle(a.Queue, "orders.invoice", queue.Options{MaxAttempts: 5}, m.invoice)
	events.OnDurable(a.Events, "order.paid", "shipping", m.ship)
	return a.Scheduler.Add("orders.remind", "0 9 * * 1-5", m.remind)
}

func (m *Module) create(c *router.Context, in NewOrder) (out Order, err error) {
	err = accounts.InTenant(c, m.db, func(tx database.Tx) (err error) {
		if out, err = m.insert(c, tx, in); err != nil {
			return err
		}
		return m.queue.EnqueueTx(c, tx, "orders.invoice", out.ID) // exists only if the order does
	})
	return out, err
}
```

`NewOrder` is filled from the JSON body and from fields tagged `path:"id"` or `query:"limit"`, and checked by its `validate` tags. Errors of package `apperr` reach the caller; all others are logged and answered with a request ID.

## Core

| Package | What it does |
|---|---|
| `app` | puts everything together, commands, orderly start and stop |
| `router` | typed handlers, middleware, CORS, limits, server-sent events, OpenAPI at `/openapi.json` |
| `database` | pgx pool, transactions that repeat after deadlocks, migrations with checksums |
| `config` | structs from the environment, `.env`, files (`NAME_FILE`) and stores of secrets |
| `module` | order of the modules |
| `events` | `Publish` to all instances at once; `Record` with a transaction, repeated until it works |
| `queue` | jobs in PostgreSQL with retries, limits per kind, and a list of those given up |
| `scheduler` | cron; one instance runs each occurrence |
| `cache` | memory or Valkey/Redis, counters, `Remember` |
| `storage` | disk or S3, signed links |
| `validation` | rules in tags, problems by field |
| `security` | sealed secrets with key rotation, passwords, one-time codes, limits, a client that reaches only public addresses |
| `logging` | `slog` with request and trace IDs; hides passwords and tokens |
| `observability` | Prometheus metrics, OpenTelemetry traces, health checks, on a port of its own |
| `webui` | serves a web interface that is built into the binary |
| `testkit` | a database for each test, the application in the process, an API client |
| `cli` | `marwa` |

## SaaS Starter Kit

| Module | What it does |
|---|---|
| `accounts` | registration, confirmed addresses, sessions, two-step login, password reset, organizations, invitations, roles, API keys, administration by staff |
| `billing` | plans, trials, features (`billing.Require`), monthly limits (`Consume`), seats |
| `webhooks` | signed and repeated events for customers (`Emit`) |
| `mail` | SMTP in the background; without a server, mails go to the log |
| `audit` | who changed what, in the same transaction |

**Access.** Every route has one of `accounts.Require("x.write")`, `accounts.SignedIn()`, `accounts.Staff()` or `router.Public()`. Otherwise the application does not start. Nobody can give others more rights than they have.

**Tenants.** Use `accounts.InTenant` for transactions. Generated tables also have row level security, so a forgotten `WHERE tenant_id` shows nothing instead of the data of others. This works only if the database user is no superuser; the application warns otherwise.

**Payments.** No payment service is connected. Implement `billing.Provider`, which has three methods, or let the staff set subscriptions with `PUT /api/v1/admin/tenants/{id}/subscription`.

**On a server of your own.** Every project has a `docker-compose.yml` with Caddy (HTTPS by itself), web and worker, PostgreSQL, Valkey, NATS with JetStream and, if wanted, ClickHouse; `install.sh`, which installs and updates all of it on Linux; and backups with restore to a point in time. `marwa make:deploy` adds these to a project that has none. See `deploy/README.md` in the project.

**Web interface.** Projects made with `-saas` have one in `web/`, with SvelteKit and Tailwind: sign-up, sign-in with a second step, password reset, invitations, dashboard, members and roles, plan and usage, API keys, webhooks, audit log, settings, the own account, and all organizations for the staff. It belongs to the project, so change it as you like. `marwa make:web` adds it to a project that has none, and `marwa make:page notes` adds a page for a module. The menu shows people only what they may use; the API checks it again.

If your interface is somewhere else, set `WEB_URL`: the links in mails lead to its pages `/verify`, `/reset` and `/invite`.

## Good to know

- **Jobs and durable events can run twice**, for example if a process dies. Make handlers cope with it.
- **Migrations only go forward.** Applied files must not change; add another one to undo something.
- **More than one instance** needs `VALKEY_ADDR`, so that limits and blocked logins count for all, `NATS_URL` for live events, and S3 for files.
- **`serve -only web` and `serve -only worker`** split requests and background work.
- **Metrics** are on `ADMIN_ADDR`, by default only for the same machine. For Prometheus, set it to `:9100` in a private network.
- **Rotating `SECRETS_KEY`**: put the new key in front, separated by a comma. Values that were sealed with the old one still open, so keep it.

## From VoicePulse and the SMS platform

| There | Here |
|---|---|
| `internal/app`, `cmd/*/main.go` | `app` |
| `internal/apperr` | `apperr`, with status and fields |
| table of routes in `internal/api` | `router`, with typed handlers |
| `platform/postgres`, `migrations` | `database`, with checksums and modules |
| `platform/security`, `internal/secrets` | `security`, with key rotation and shared counters |
| `platform/telemetry` | `observability` |
| `platform/valkeyx` | `cache` |
| leader lock of VoicePulse | `scheduler`, where instances share the tasks |
| `internal/bus`, `platform/natsx` | `events`, `queue` |
| `internal/auth` of both | `saas/accounts` |
| `internal/notify` | `saas/webhooks`, `saas/mail` |

JetStream and ClickHouse are not included. The queue is for jobs, not for streams of packets or messages: those should keep JetStream, which they can use with the connection in `app.App.NATS`.

## Tests

`make test` starts throwaway services in Docker and runs everything; `make race` adds the race detector.

## License

[MIT](LICENSE)
