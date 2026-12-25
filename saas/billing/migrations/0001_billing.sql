CREATE TABLE subscriptions ( -- tenants without one are on trial or on the default plan
	tenant_id     uuid PRIMARY KEY REFERENCES tenants ON DELETE CASCADE,
	plan          text NOT NULL,
	status        text NOT NULL CHECK (status IN ('active', 'past_due', 'canceled')),
	period_end    timestamptz, -- NULL: without end
	cancel_at_end boolean NOT NULL DEFAULT false,
	reference     text NOT NULL DEFAULT '', -- at the payment provider
	reported_at   timestamptz, -- by the payment provider
	changed_at    timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX subscriptions_end ON subscriptions (period_end) WHERE status <> 'canceled';
CREATE TABLE usage_counters (
	tenant_id uuid NOT NULL REFERENCES tenants ON DELETE CASCADE,
	meter     text NOT NULL,
	month     date NOT NULL,
	used      bigint NOT NULL,
	PRIMARY KEY (tenant_id, meter, month)
);
