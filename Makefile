.PHONY: install services test race down
install: ; go install ./cmd/marwa

# Throwaway PostgreSQL, Valkey and NATS on ports 45432, 46379 and 44222.
services: ; docker compose -f deploy/test/compose.yml up -d --wait
down: ; docker compose -f deploy/test/compose.yml down

# TEST_ALL makes tests fail, not skip, if a service is missing.
export TEST_ALL = 1
export TEST_DATABASE_URL = postgres://postgres:test@127.0.0.1:45432/postgres
export TEST_VALKEY_ADDR = 127.0.0.1:46379
export TEST_NATS_URL = nats://127.0.0.1:44222
test: services ; go vet ./... && go test ./...
race: services ; go test -race $$(go list ./... | grep -v /cli)
