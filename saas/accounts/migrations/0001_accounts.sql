CREATE TABLE users (
	id                uuid PRIMARY KEY,
	email             text NOT NULL UNIQUE CHECK (email = lower(email)),
	name              text NOT NULL,
	password_hash     text NOT NULL,
	email_verified_at timestamptz,
	is_staff          boolean NOT NULL DEFAULT false, -- works for the operator of the platform
	disabled_at       timestamptz,
	two_step_secret   bytea, -- sealed
	two_step_pending  bytea, -- sealed; waits for the first code
	two_step_used     bigint NOT NULL DEFAULT 0,
	recovery_codes    bytea[] NOT NULL DEFAULT '{}', -- hashes
	created_at        timestamptz NOT NULL DEFAULT now(),
	last_login_at     timestamptz
);
CREATE TABLE tenants (
	id         uuid PRIMARY KEY,
	name       text NOT NULL,
	slug       text NOT NULL UNIQUE,
	status     text NOT NULL DEFAULT 'active' CHECK (status IN ('active', 'suspended')),
	created_at timestamptz NOT NULL DEFAULT now()
);
CREATE TABLE roles ( -- besides the built-in ones
	tenant_id   uuid NOT NULL REFERENCES tenants ON DELETE CASCADE,
	name        text NOT NULL,
	permissions text[] NOT NULL,
	PRIMARY KEY (tenant_id, name)
);
CREATE TABLE memberships (
	tenant_id  uuid NOT NULL REFERENCES tenants ON DELETE CASCADE,
	user_id    uuid NOT NULL REFERENCES users ON DELETE CASCADE,
	role       text NOT NULL,
	created_at timestamptz NOT NULL DEFAULT now(),
	PRIMARY KEY (tenant_id, user_id)
);
CREATE INDEX memberships_user ON memberships (user_id);
CREATE TABLE sessions (
	id         uuid NOT NULL UNIQUE,
	token_hash bytea PRIMARY KEY,
	user_id    uuid NOT NULL REFERENCES users ON DELETE CASCADE,
	tenant_id  uuid REFERENCES tenants ON DELETE SET NULL, -- that the user works in
	ip         text NOT NULL,
	user_agent text NOT NULL,
	created_at timestamptz NOT NULL DEFAULT now(),
	seen_at    timestamptz NOT NULL DEFAULT now(),
	expires_at timestamptz NOT NULL
);
CREATE INDEX sessions_user ON sessions (user_id);
CREATE TABLE user_tokens ( -- in links that are sent by mail
	token_hash bytea PRIMARY KEY,
	user_id    uuid NOT NULL REFERENCES users ON DELETE CASCADE,
	purpose    text NOT NULL,
	expires_at timestamptz NOT NULL
);
CREATE INDEX user_tokens_user ON user_tokens (user_id, purpose);
CREATE TABLE invitations (
	id         uuid PRIMARY KEY,
	tenant_id  uuid NOT NULL REFERENCES tenants ON DELETE CASCADE,
	email      text NOT NULL,
	role       text NOT NULL,
	token_hash bytea NOT NULL UNIQUE,
	invited_by text NOT NULL,
	created_at timestamptz NOT NULL DEFAULT now(),
	expires_at timestamptz NOT NULL,
	UNIQUE (tenant_id, email)
);
CREATE TABLE api_keys (
	id           uuid PRIMARY KEY,
	tenant_id    uuid NOT NULL REFERENCES tenants ON DELETE CASCADE,
	name         text NOT NULL,
	hint         text NOT NULL, -- the first characters, to recognize it
	key_hash     bytea NOT NULL UNIQUE,
	permissions  text[] NOT NULL,
	created_by   text NOT NULL,
	created_at   timestamptz NOT NULL DEFAULT now(),
	expires_at   timestamptz,
	last_used_at timestamptz
);
CREATE INDEX api_keys_tenant ON api_keys (tenant_id);
