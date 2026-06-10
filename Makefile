.PHONY: up down migrate migrate-test test build run

DB_URL  = postgres://admin:admin123@localhost:5432/wallet_service?sslmode=disable
TEST_DB = postgres://admin:admin123@localhost:5432/wallet_service_test?sslmode=disable

up:
	docker compose up -d postgres postgres_test
	@echo "Waiting for databases to be ready..."
	@sleep 3

down:
	docker compose down

migrate:
	psql "$(DB_URL)" -f migrations/001_initial_schema.sql

migrate-test:
	psql "$(TEST_DB)" -f migrations/001_initial_schema.sql

seed:
	psql "$(DB_URL)" -c "INSERT INTO wallets (id, balance) VALUES ('wallet_1', 10000), ('wallet_2', 5000) ON CONFLICT DO NOTHING"

test: migrate-test
	TEST_DATABASE_URL="$(TEST_DB)" go test ./tests/... -v -count=1 -race -timeout 60s

build:
	go build -o bin/server ./cmd/server

run: migrate seed
	DATABASE_URL="$(DB_URL)" go run ./cmd/server
