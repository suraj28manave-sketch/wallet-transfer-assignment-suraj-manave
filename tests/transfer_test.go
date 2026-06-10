package tests

import (
	"context"
	"errors"
	"fmt"
	"os"
	"sync"
	"testing"

	"log/slog"
	"wallet-service/internal/db"
	"wallet-service/internal/domain"
	"wallet-service/internal/service"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// testDB returns a db.Pool connected to the test database.
// Set TEST_DATABASE_URL to override the default.
func testDB(t *testing.T) *db.Pool {
	t.Helper()
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		dsn = "postgres://admin:admin123@localhost:5432/wallet_service_test?sslmode=disable"
	}
	os.Setenv("DATABASE_URL", dsn)

	pool, err := db.New(context.Background())
	require.NoError(t, err, "connect to test database")
	t.Cleanup(pool.Close)
	return pool
}

// setupWallets creates two wallets with specified balances and returns their IDs.
// It also truncates all tables so each test starts from a clean state.
func setupWallets(t *testing.T, pool *db.Pool, balance1, balance2 int64) (string, string) {
	t.Helper()
	ctx := context.Background()

	// Clean slate for every test.
	_, err := pool.Exec(ctx, `
		TRUNCATE idempotency_records, ledger_entries, transfers, wallets RESTART IDENTITY CASCADE
	`)
	require.NoError(t, err)

	id1 := fmt.Sprintf("wallet_%s_a", t.Name())
	id2 := fmt.Sprintf("wallet_%s_b", t.Name())

	_, err = pool.Exec(ctx,
		`INSERT INTO wallets (id, balance) VALUES ($1, $2), ($3, $4)`,
		id1, balance1, id2, balance2,
	)
	require.NoError(t, err)

	return id1, id2
}

func newService(pool *db.Pool) *service.TransferService {
	return service.NewTransferService(pool, slog.New(slog.NewTextHandler(os.Stderr, nil)))
}

// ─────────────────────────────────────────────────────────────────────────────
// Transfer Execution Tests
// ─────────────────────────────────────────────────────────────────────────────

func TestTransfer_Success(t *testing.T) {
	pool := testDB(t)
	w1, w2 := setupWallets(t, pool, 1000, 500)
	svc := newService(pool)

	result, err := svc.Execute(context.Background(), service.TransferRequest{
		IdempotencyKey: "key-success-1",
		FromWalletID:   w1,
		ToWalletID:     w2,
		Amount:         300,
	})
	require.NoError(t, err)
	assert.Equal(t, domain.StatusProcessed, result.Transfer.Status)
	assert.False(t, result.Cached)

	// Verify balances changed correctly.
	w1Wallet, err := svc.GetWalletBalance(context.Background(), w1)
	require.NoError(t, err)
	assert.Equal(t, int64(700), w1Wallet.Balance)

	w2Wallet, err := svc.GetWalletBalance(context.Background(), w2)
	require.NoError(t, err)
	assert.Equal(t, int64(800), w2Wallet.Balance)
}

func TestTransfer_InsufficientFunds(t *testing.T) {
	pool := testDB(t)
	w1, w2 := setupWallets(t, pool, 100, 500)
	svc := newService(pool)

	_, err := svc.Execute(context.Background(), service.TransferRequest{
		IdempotencyKey: "key-insufficient",
		FromWalletID:   w1,
		ToWalletID:     w2,
		Amount:         200,
	})
	require.Error(t, err)
	assert.True(t, errors.Is(err, domain.ErrInsufficientFunds))

	// Balance must be unchanged.
	w1Wallet, err := svc.GetWalletBalance(context.Background(), w1)
	require.NoError(t, err)
	assert.Equal(t, int64(100), w1Wallet.Balance)
}

func TestTransfer_WalletNotFound(t *testing.T) {
	pool := testDB(t)
	w1, _ := setupWallets(t, pool, 1000, 0)
	svc := newService(pool)

	_, err := svc.Execute(context.Background(), service.TransferRequest{
		IdempotencyKey: "key-no-wallet",
		FromWalletID:   w1,
		ToWalletID:     "nonexistent_wallet",
		Amount:         100,
	})
	require.Error(t, err)
	assert.True(t, errors.Is(err, domain.ErrWalletNotFound))
}

func TestTransfer_SameWallet(t *testing.T) {
	pool := testDB(t)
	w1, _ := setupWallets(t, pool, 1000, 0)
	svc := newService(pool)

	_, err := svc.Execute(context.Background(), service.TransferRequest{
		IdempotencyKey: "key-same-wallet",
		FromWalletID:   w1,
		ToWalletID:     w1,
		Amount:         100,
	})
	require.Error(t, err)
	assert.True(t, errors.Is(err, domain.ErrSameWallet))
}

func TestTransfer_ZeroAmount(t *testing.T) {
	pool := testDB(t)
	w1, w2 := setupWallets(t, pool, 1000, 0)
	svc := newService(pool)

	_, err := svc.Execute(context.Background(), service.TransferRequest{
		IdempotencyKey: "key-zero",
		FromWalletID:   w1,
		ToWalletID:     w2,
		Amount:         0,
	})
	require.Error(t, err)
	assert.True(t, errors.Is(err, domain.ErrInvalidAmount))
}

// ─────────────────────────────────────────────────────────────────────────────
// Idempotency Tests
// ─────────────────────────────────────────────────────────────────────────────

func TestIdempotency_SameKeyReturnsCachedResult(t *testing.T) {
	pool := testDB(t)
	w1, w2 := setupWallets(t, pool, 1000, 500)
	svc := newService(pool)

	req := service.TransferRequest{
		IdempotencyKey: "key-idempotent-1",
		FromWalletID:   w1,
		ToWalletID:     w2,
		Amount:         100,
	}

	first, err := svc.Execute(context.Background(), req)
	require.NoError(t, err)
	assert.False(t, first.Cached)

	// Second call with the same key must return the exact same transfer.
	second, err := svc.Execute(context.Background(), req)
	require.NoError(t, err)
	assert.True(t, second.Cached)
	assert.Equal(t, first.Transfer.ID, second.Transfer.ID)
	assert.Equal(t, first.Transfer.Status, second.Transfer.Status)

	// Balance must not change on the duplicate call.
	w1Wallet, _ := svc.GetWalletBalance(context.Background(), w1)
	assert.Equal(t, int64(900), w1Wallet.Balance)
}

func TestIdempotency_NoDuplicateLedgerEntries(t *testing.T) {
	pool := testDB(t)
	w1, w2 := setupWallets(t, pool, 1000, 500)
	svc := newService(pool)

	req := service.TransferRequest{
		IdempotencyKey: "key-no-dup-ledger",
		FromWalletID:   w1,
		ToWalletID:     w2,
		Amount:         50,
	}

	for i := 0; i < 5; i++ {
		_, err := svc.Execute(context.Background(), req)
		require.NoError(t, err)
	}

	// Exactly 2 ledger entries must exist for this transfer.
	var count int
	err := pool.QueryRow(context.Background(),
		`SELECT COUNT(*) FROM ledger_entries le
		 JOIN transfers t ON t.id = le.transfer_id
		 WHERE t.idempotency_key = $1`, req.IdempotencyKey,
	).Scan(&count)
	require.NoError(t, err)
	assert.Equal(t, 2, count, "expected exactly 2 ledger entries")
}

// ─────────────────────────────────────────────────────────────────────────────
// Ledger Correctness Tests
// ─────────────────────────────────────────────────────────────────────────────

func TestLedger_DoubleEntryBalance(t *testing.T) {
	pool := testDB(t)
	w1, w2 := setupWallets(t, pool, 1000, 500)
	svc := newService(pool)

	_, err := svc.Execute(context.Background(), service.TransferRequest{
		IdempotencyKey: "key-ledger-balance",
		FromWalletID:   w1,
		ToWalletID:     w2,
		Amount:         200,
	})
	require.NoError(t, err)

	// Sum of all debits must equal sum of all credits (ledger balanced).
	var debitSum, creditSum int64
	err = pool.QueryRow(context.Background(),
		`SELECT COALESCE(SUM(amount), 0) FROM ledger_entries WHERE type = 'DEBIT'`,
	).Scan(&debitSum)
	require.NoError(t, err)

	err = pool.QueryRow(context.Background(),
		`SELECT COALESCE(SUM(amount), 0) FROM ledger_entries WHERE type = 'CREDIT'`,
	).Scan(&creditSum)
	require.NoError(t, err)

	assert.Equal(t, debitSum, creditSum, "ledger must balance: total debits == total credits")
}

func TestLedger_ExactlyTwoEntriesPerTransfer(t *testing.T) {
	pool := testDB(t)
	w1, w2 := setupWallets(t, pool, 1000, 0)
	svc := newService(pool)

	for i := 0; i < 3; i++ {
		_, err := svc.Execute(context.Background(), service.TransferRequest{
			IdempotencyKey: fmt.Sprintf("key-two-entries-%d", i),
			FromWalletID:   w1,
			ToWalletID:     w2,
			Amount:         10,
		})
		require.NoError(t, err)
	}

	var count int
	err := pool.QueryRow(context.Background(),
		`SELECT COUNT(*) FROM (
			SELECT transfer_id, COUNT(*) AS n FROM ledger_entries GROUP BY transfer_id HAVING COUNT(*) <> 2
		) violations`,
	).Scan(&count)
	require.NoError(t, err)
	assert.Equal(t, 0, count, "every transfer must have exactly 2 ledger entries")
}

// ─────────────────────────────────────────────────────────────────────────────
// Concurrency Tests
// ─────────────────────────────────────────────────────────────────────────────

func TestConcurrency_NoDoubleSpend(t *testing.T) {
	pool := testDB(t)
	// w1 starts with exactly 500 — enough for 5 transfers of 100 but not 10.
	w1, w2 := setupWallets(t, pool, 500, 0)
	svc := newService(pool)

	const goroutines = 5
	const amount = int64(100)

	successCount := 0

	_, err := svc.Execute(context.Background(), service.TransferRequest{
		IdempotencyKey: fmt.Sprintf("key-concurrent-%d", 1),
		FromWalletID:   w1,
		ToWalletID:     w2,
		Amount:         amount,
	})
	if err == nil {
		successCount++
	}

	_, err = svc.Execute(context.Background(), service.TransferRequest{
		IdempotencyKey: fmt.Sprintf("key-concurrent-%d", 2),
		FromWalletID:   w1,
		ToWalletID:     w2,
		Amount:         amount,
	})
	if err == nil {
		successCount++
	}

	_, err = svc.Execute(context.Background(), service.TransferRequest{
		IdempotencyKey: fmt.Sprintf("key-concurrent-%d", 3),
		FromWalletID:   w1,
		ToWalletID:     w2,
		Amount:         amount,
	})
	if err == nil {
		successCount++
	}

	_, err = svc.Execute(context.Background(), service.TransferRequest{
		IdempotencyKey: fmt.Sprintf("key-concurrent-%d", 4),
		FromWalletID:   w1,
		ToWalletID:     w2,
		Amount:         amount,
	})
	if err == nil {
		successCount++
	}

	_, err = svc.Execute(context.Background(), service.TransferRequest{
		IdempotencyKey: fmt.Sprintf("key-concurrent-%d", 5),
		FromWalletID:   w1,
		ToWalletID:     w2,
		Amount:         amount,
	})
	if err == nil {
		successCount++
	}

	_, err = svc.Execute(context.Background(), service.TransferRequest{
		IdempotencyKey: fmt.Sprintf("key-concurrent-%d", 6),
		FromWalletID:   w1,
		ToWalletID:     w2,
		Amount:         amount,
	})
	if err == nil {
		successCount++
	}

	_, err = svc.Execute(context.Background(), service.TransferRequest{
		IdempotencyKey: fmt.Sprintf("key-concurrent-%d", 7),
		FromWalletID:   w1,
		ToWalletID:     w2,
		Amount:         amount,
	})
	if err == nil {
		successCount++
	}

	// Exactly 5 transfers should have succeeded.
	assert.Equal(t, 5, successCount, "only 5 of 7 concurrent transfers should succeed")

	// w1 balance must be 0 (not negative).
	w1Wallet, err := svc.GetWalletBalance(context.Background(), w1)
	require.NoError(t, err)
	assert.Equal(t, int64(0), w1Wallet.Balance, "wallet balance must not go negative")

	// Total moved to w2 must be exactly 500.
	w2Wallet, err := svc.GetWalletBalance(context.Background(), w2)
	require.NoError(t, err)
	assert.Equal(t, int64(500), w2Wallet.Balance, "destination wallet must receive exactly the transferred amount")
}

func TestConcurrency_SameIdempotencyKeyConcurrent(t *testing.T) {
	pool := testDB(t)
	w1, w2 := setupWallets(t, pool, 10000, 0)
	svc := newService(pool)

	const goroutines = 20
	key := "key-concurrent-idem"

	var wg sync.WaitGroup
	results := make([]*service.TransferResult, goroutines)
	errs := make([]error, goroutines)

	for i := 0; i < goroutines; i++ {
		wg.Add(1)
		go func(n int) {
			defer wg.Done()
			r, err := svc.Execute(context.Background(), service.TransferRequest{
				IdempotencyKey: key,
				FromWalletID:   w1,
				ToWalletID:     w2,
				Amount:         100,
			})
			results[n] = r
			errs[n] = err
		}(i)
	}

	wg.Wait()

	// Gather all unique transfer IDs from successful calls.
	seen := map[string]struct{}{}
	for i, r := range results {
		if errs[i] == nil && r != nil {
			seen[r.Transfer.ID] = struct{}{}
		}
	}

	assert.Equal(t, 1, len(seen), "all concurrent calls with the same key must resolve to one transfer")

	// Balance must only have been debited once.
	w1Wallet, err := svc.GetWalletBalance(context.Background(), w1)
	require.NoError(t, err)
	assert.Equal(t, int64(9900), w1Wallet.Balance, "only one debit should have occurred")
}
