CREATE TABLE marwa_jobs (
	id           bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
	kind         text NOT NULL,
	payload      json NOT NULL,
	attempt      int NOT NULL DEFAULT 0,
	max_attempts int NOT NULL,
	run_at       timestamptz NOT NULL, -- while a job runs: when its lease ends
	unique_key   text,
	last_error   text,
	dead_at      timestamptz, -- given up; kept for inspection
	created_at   timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX marwa_jobs_due ON marwa_jobs (run_at, id) WHERE dead_at IS NULL;
CREATE INDEX marwa_jobs_dead ON marwa_jobs (dead_at) WHERE dead_at IS NOT NULL;
CREATE UNIQUE INDEX marwa_jobs_unique ON marwa_jobs (unique_key) WHERE dead_at IS NULL;
