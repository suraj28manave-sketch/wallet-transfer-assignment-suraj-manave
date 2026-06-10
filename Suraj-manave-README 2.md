# Wallet Transfer Service

A reliable wallet-to-wallet transfer service built with **Go** and **PostgreSQL**, implementing idempotent exactly-once semantics, double-entry ledger bookkeeping, and safe concurrent execution.

---

## Quick Start

```bash
# Start PostgreSQL instances (dev + test)
make up

# Apply schema to dev database
make migrate

# Seed test wallets
make seed

# Run the server (http://localhost:8080)
make run

# Run tests (applies schema to test DB automatically)
make test
```

---

## API

### POST /transfers

Create a transfer. Providing the same `idempotencyKey` more than once returns the original result without executing the transfer again.

```bash
curl -X POST http://localhost:8080/transfers \
  -H "Content-Type: application/json" \
  -d '{
    "idempotencyKey": "abc123",
    "fromWalletId": "wallet_1",
    "toWalletId": "wallet_2",
    "amount": 100
  }'
```

Response (`201 Created` on first call, `200 OK` on replay):

```json
{
  "id": "550e8400-...",
  "idempotencyKey": "abc123",
  "fromWalletId": "wallet_1",
  "toWalletId": "wallet_2",
  "amount": 100,
  "status": "PROCESSED",
  "createdAt": "2024-01-01T00:00:00Z",
  "updatedAt": "2024-01-01T00:00:00Z",
  "cached": false
}
```

### GET /transfers/{id}

Fetch a transfer by ID.

### GET /wallets/{id}/balance

Fetch the current balance for a wallet.

---

## Architecture

```
cmd/server/          → main entry point, wires dependencies
internal/
  domain/            → entities, state machine, validation rules
  db/                → PostgreSQL pool, transaction helper
  repository/        → persistence (one struct per entity, DBTX interface)
  service/           → business logic, orchestration, idempotency
  handler/           → HTTP handlers, request/response mapping
migrations/          → SQL DDL
tests/               → integration tests
```

### Layer Responsibilities

| Layer | Responsibility |
|-------|---------------|
| Handler | Decode request, validate inputs, map errors to HTTP status codes |
| Service | Business rules, idempotency logic, transaction orchestration |
| Repository | All SQL — no business logic |
| Domain | Pure Go types, state machine, validation predicates |

The `DBTX` interface in the repository package means every repository works the same way whether it's called with a `*pgxpool.Pool` or a `pgx.Tx`, keeping transactional composition clean.

---

## Database Schema

```sql
wallets           (id, balance, created_at, updated_at)
transfers         (id, idempotency_key UNIQUE, from_wallet_id, to_wallet_id, amount, status, ...)
ledger_entries    (id, wallet_id, transfer_id, type, amount, ...)
idempotency_records (key PRIMARY KEY, transfer_id, created_at)
```

Key constraints:
- `wallets.balance >= 0` — DB-level guard against negative balances
- `transfers.idempotency_key UNIQUE` — prevents duplicate rows
- `ledger_entries UNIQUE (transfer_id, type)` — enforces exactly one DEBIT and one CREDIT per transfer
- `transfers CHECK (from_wallet_id <> to_wallet_id)` — prevents self-transfers
- All `amount` columns have `CHECK (amount > 0)`

**Why store balance instead of deriving it?**

Deriving balance from ledger rows requires scanning and summing all entries for a wallet on every read. Storing balance keeps reads O(1) and avoids table scans under load. The tradeoff is that balance updates must always happen inside the same transaction as the ledger writes — which this service does.

---

## Idempotency Strategy

The service uses a **transactional idempotency table** approach:

1. **Before any work**, check `idempotency_records` for the key. If found, return the cached transfer.
2. **Inside a serializable transaction**, execute the transfer and insert the idempotency record atomically. A `UNIQUE` constraint on `idempotency_records.key` means only one winner when two requests race on the same key.
3. **On `unique_violation`** (concurrent race), retry the lookup and return the winner's result.

This guarantees:
- No duplicate transfers, even under concurrent retries
- The idempotency record is never committed without a corresponding transfer (same transaction)
- The original result is always returned identically

---

## Concurrency Strategy

**Isolation level: Serializable**

PostgreSQL's `SERIALIZABLE` isolation prevents phantom reads and write skew. This means two concurrent reads of a wallet balance will not both see the same value and both proceed — one will fail and be retried.

**Row-level locks (SELECT FOR UPDATE)**

Both wallets are locked at the start of every transfer transaction. To prevent deadlocks between two concurrent transfers touching the same pair of wallets in opposite directions, locks are **always acquired in alphabetical wallet-ID order**:

```go
first, second := w1, w2
if first > second {
    first, second = second, first
}
```

This ensures `(wallet_A, wallet_B)` and `(wallet_B, wallet_A)` transfers acquire locks in the same sequence, so neither can deadlock the other.

---

## Transfer State Machine

```
PENDING ──► PROCESSED
        └─► FAILED
```

Transfers are created as `PENDING` and immediately transitioned to `PROCESSED` on success, or left as `PENDING` on rollback (the row never commits). `FAILED` is available for future partial-execution workflows (e.g. asynchronous processing).

---

## Failure Modes Considered

| Scenario | Behaviour |
|----------|-----------|
| Duplicate request (same idempotencyKey) | Returns cached result, no side effects |
| Concurrent race on same idempotencyKey | One wins; others detect via unique constraint and return winner's result |
| Insufficient funds | `422 Unprocessable Entity`, no ledger entries written |
| Wallet not found | `404 Not Found`, transaction rolled back |
| DB failure mid-transaction | Full rollback; no partial state committed |
| Network retry after timeout | Idempotency key prevents duplicate debit on retry |

---

## Testing

Tests are integration tests that run against a real PostgreSQL instance (`wallet_service_test` database). This ensures we're testing actual transaction semantics and lock behaviour, not mocks.

```bash
make test
```

Test coverage:
- ✅ Successful transfer, balance assertions
- ✅ Insufficient funds
- ✅ Wallet not found
- ✅ Same wallet rejected
- ✅ Zero/negative amount rejected
- ✅ Idempotency: same key returns cached result
- ✅ Idempotency: no duplicate ledger entries on N replays
- ✅ Ledger: sum of debits == sum of credits
- ✅ Ledger: exactly 2 entries per transfer
- ✅ Concurrency: no double-spend (10 goroutines, balance allows only 5)
- ✅ Concurrency: same idempotency key from 20 goroutines → single transfer

Tests run with `-race` to catch data races in the service layer.

---

## Assumptions & Tradeoffs

- **Amounts are in minor units (e.g. cents)**. There is no floating-point arithmetic anywhere in the service.
- **No authentication** — out of scope for this assignment.
- **No wallet creation API** — wallets are seeded via SQL for now.
- **Serializable isolation adds overhead** vs. `READ COMMITTED + explicit locks`. For very high throughput, `READ COMMITTED` + `SELECT FOR UPDATE` + `NOWAIT` with application-level retry would be faster, but serializable is clearer in intent and correctness.
- **`idempotency_records` is separate from `transfers`** even though `transfers.idempotency_key` is already unique. This separation makes the idempotency lookup/insert explicit as a first-class concept, and allows the constraint to be the single source of truth for deduplication racing.

---

## AI Usage Note

This implementation was built with **Claude** (claude.ai / Claude Sonnet 4).

**How I used it:**
- Described the problem requirements and architecture goals upfront
- Reviewed each generated layer critically — particularly the concurrency strategy (deadlock-prevention ordering, isolation level choice) and idempotency race handling
- Asked follow-up questions on tradeoffs (derived vs. stored balance, READ COMMITTED vs. SERIALIZABLE)
- Wrote test assertions and verified they matched the intended behaviours before accepting them

The AI accelerated scaffolding and boilerplate but the design decisions (lock ordering, transactional idempotency insertion, DBTX interface pattern) were reviewed and understood before committing. I'd be comfortable explaining and extending any part of this code in a review discussion.
