CREATE TABLE audit_log (
	id        bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
	at        timestamptz NOT NULL DEFAULT now(),
	tenant_id uuid, -- without a reference: the log outlives what it is about
	actor     text NOT NULL,
	actor_id  text NOT NULL,
	ip        text NOT NULL,
	action    text NOT NULL,
	object    text NOT NULL,
	details   jsonb
);
CREATE INDEX audit_log_tenant ON audit_log (tenant_id, id DESC);
CREATE INDEX audit_log_at ON audit_log (at);
