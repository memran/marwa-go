CREATE TABLE marwa_schedule (
	name text PRIMARY KEY,
	slot timestamptz NOT NULL -- the last time that an instance has taken
);
