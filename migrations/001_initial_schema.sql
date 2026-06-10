-- Migration: 001_initial_schema.sql
-- Run this against your PostgreSQL database before starting the service.

BEGIN;

-- Wallets table. Balance stored in minor units (cents) as BIGINT
-- to avoid floating-point rounding errors.
CREATE TABLE IF NOT EXISTS wallets (
    id         TEXT        PRIMARY KEY,
    balance    BIGINT      NOT NULL DEFAULT 0
                           CHECK (balance >= 0),  -- enforce non-negative balance at DB level
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

-- Transfers table. Records every transfer attempt and its final state.
CREATE TABLE IF NOT EXISTS transfers (
    id               TEXT           PRIMARY KEY,
    idempotency_key  TEXT           NOT NULL UNIQUE,
    from_wallet_id   TEXT           NOT NULL REFERENCES wallets(id),
    to_wallet_id     TEXT           NOT NULL REFERENCES wallets(id),
    amount           BIGINT         NOT NULL CHECK (amount > 0),
    status           TEXT           NOT NULL CHECK (status IN ('PENDING', 'PROCESSED', 'FAILED')),
    created_at       TIMESTAMPTZ    NOT NULL DEFAULT NOW(),
    updated_at       TIMESTAMPTZ    NOT NULL DEFAULT NOW(),
    CONSTRAINT transfers_different_wallets CHECK (from_wallet_id <> to_wallet_id)
);

-- Index for common queries by wallet.
CREATE INDEX IF NOT EXISTS idx_transfers_from_wallet ON transfers(from_wallet_id);
CREATE INDEX IF NOT EXISTS idx_transfers_to_wallet   ON transfers(to_wallet_id);

-- Double-entry ledger. Every transfer produces exactly one DEBIT and one CREDIT.
-- The unique index on (transfer_id, type) enforces this at the database level.
CREATE TABLE IF NOT EXISTS ledger_entries (
    id          TEXT        PRIMARY KEY,
    wallet_id   TEXT        NOT NULL REFERENCES wallets(id),
    transfer_id TEXT        NOT NULL REFERENCES transfers(id),
    type        TEXT        NOT NULL CHECK (type IN ('DEBIT', 'CREDIT')),
    amount      BIGINT      NOT NULL CHECK (amount > 0),
    created_at  TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    UNIQUE (transfer_id, type)  -- guarantees exactly one DEBIT and one CREDIT per transfer
);

CREATE INDEX IF NOT EXISTS idx_ledger_wallet ON ledger_entries(wallet_id);

-- Idempotency records. The unique constraint on key is the core deduplication guard.
-- This table is written inside the same transaction as the transfer, so if the
-- transfer rolls back the idempotency record is never committed.
CREATE TABLE IF NOT EXISTS idempotency_records (
    key         TEXT        PRIMARY KEY,
    transfer_id TEXT        NOT NULL REFERENCES transfers(id),
    created_at  TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

COMMIT;

-- Seed data for local development / integration tests.
-- INSERT INTO wallets (id, balance) VALUES ('wallet_1', 10000), ('wallet_2', 5000);
