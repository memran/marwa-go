package app

import (
	"errors"
	"time"
)

// Config are the settings of the framework. Modules have their own.
type Config struct {
	Name    string `env:"APP_NAME" default:"app" about:"lower case; prefixes cache keys and events"`
	Env     string `env:"APP_ENV" default:"development" about:"development, test or production"`
	URL     string `env:"APP_URL" default:"http://localhost:8080" about:"public address, for links"`
	Version string `env:"APP_VERSION" default:"dev"`

	HTTPAddr        string        `env:"HTTP_ADDR" default:":8080"`
	AdminAddr       string        `env:"ADMIN_ADDR" default:"127.0.0.1:9100" about:"metrics and health checks; keep it private"`
	Profiler        bool          `env:"PPROF" about:"serve the Go profiler on ADMIN_ADDR"`
	TrustProxy      bool          `env:"TRUST_PROXY" about:"take the address of callers from X-Forwarded-For"`
	CORSOrigins     []string      `env:"CORS_ORIGINS" about:"websites that may use the API, such as https://app.example.com"`
	RateLimit       int           `env:"RATE_LIMIT" default:"600" about:"requests per minute and address; 0 is no limit"`
	RequestTimeout  time.Duration `env:"REQUEST_TIMEOUT" default:"30s"`
	ShutdownTimeout time.Duration `env:"SHUTDOWN_TIMEOUT" default:"25s" about:"for running requests, and again for running jobs"`

	LogLevel  string `env:"LOG_LEVEL" default:"info"`
	LogFormat string `env:"LOG_FORMAT" about:"json or text; the default depends on APP_ENV"`

	DatabaseURL      string `env:"DATABASE_URL" secret:"true" about:"PostgreSQL; empty: no database, and jobs in memory"`
	DatabaseMaxConns int32  `env:"DATABASE_MAX_CONNS" default:"20"`
	AutoMigrate      bool   `env:"AUTO_MIGRATE" default:"true" about:"apply migrations at the start"`

	ValkeyAddr     string `env:"VALKEY_ADDR" about:"Valkey or Redis; empty: cache in memory"`
	ValkeySentinel string `env:"VALKEY_SENTINEL" about:"name of the group if VALKEY_ADDR lists sentinels"`
	ValkeyPassword string `env:"VALKEY_PASSWORD" secret:"true"`

	NATSURL   string `env:"NATS_URL" about:"carries live events between instances; empty: within one"`
	NATSToken string `env:"NATS_TOKEN" secret:"true"`

	QueueConcurrency int    `env:"QUEUE_CONCURRENCY" default:"10" about:"jobs at a time in each instance"`
	TimeZone         string `env:"TIME_ZONE" default:"UTC" about:"of scheduled tasks"`

	SecretsKey string `env:"SECRETS_KEY" secret:"true" about:"from: marwa key. To rotate, put the new key first: new,old"`

	StorageDir  string `env:"STORAGE_DIR" default:"storage" about:"for files, unless S3_BUCKET is set"`
	S3Endpoint  string `env:"S3_ENDPOINT" default:"https://s3.amazonaws.com"`
	S3Region    string `env:"S3_REGION" default:"us-east-1"`
	S3Bucket    string `env:"S3_BUCKET"`
	S3AccessKey string `env:"S3_ACCESS_KEY" secret:"true"`
	S3SecretKey string `env:"S3_SECRET_KEY" secret:"true"`

	TraceEndpoint string  `env:"OTEL_EXPORTER_OTLP_ENDPOINT" about:"OpenTelemetry collector, such as http://localhost:4318"`
	TraceShare    float64 `env:"TRACE_SHARE" default:"1" about:"part of the requests to trace, 0 to 1"`
}

// Production reports whether real users depend on this instance.
func (c Config) Production() bool { return c.Env == "production" }

func (c Config) check() error {
	var problems []error
	if c.Env != "development" && c.Env != "test" && c.Env != "production" {
		problems = append(problems, errors.New("APP_ENV must be development, test or production"))
	}
	if c.Production() && c.SecretsKey == "" {
		problems = append(problems, errors.New("SECRETS_KEY is required in production; create one with: marwa key"))
	}
	if c.QueueConcurrency < 1 {
		problems = append(problems, errors.New("QUEUE_CONCURRENCY must be at least 1"))
	}
	return errors.Join(problems...)
}
