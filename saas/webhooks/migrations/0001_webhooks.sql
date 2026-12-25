CREATE TABLE webhooks (
	id          uuid PRIMARY KEY,
	tenant_id   uuid NOT NULL REFERENCES tenants ON DELETE CASCADE,
	url         text NOT NULL,
	events      text[] NOT NULL, -- empty: all
	secret      bytea NOT NULL,  -- sealed
	disabled_at timestamptz,
	created_at  timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX webhooks_tenant ON webhooks (tenant_id);
CREATE TABLE webhook_deliveries (
	id           uuid PRIMARY KEY,
	webhook_id   uuid NOT NULL REFERENCES webhooks ON DELETE CASCADE,
	event        text NOT NULL,
	payload      text NOT NULL, -- exactly what is signed
	attempts     int NOT NULL DEFAULT 0,
	result       text NOT NULL DEFAULT 'waiting',
	created_at   timestamptz NOT NULL DEFAULT now(),
	delivered_at timestamptz
);
CREATE INDEX webhook_deliveries_webhook ON webhook_deliveries (webhook_id, id DESC);
CREATE INDEX webhook_deliveries_created ON webhook_deliveries (created_at);
