package repository

import (
	"context"
	"errors"
	"fmt"

	"wallet-service/internal/domain"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// DBTX is satisfied by both *pgxpool.Pool and pgx.Tx, allowing repositories
// to work inside or outside a transaction without changing their signature.
type DBTX interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
}

// WalletRepository handles wallet persistence.
type WalletRepository struct{ db DBTX }

func NewWalletRepository(db DBTX) *WalletRepository {
	return &WalletRepository{db: db}
}

// GetByIDForUpdate fetches a wallet and acquires a row-level lock (SELECT FOR UPDATE).
// This prevents concurrent transactions from reading a stale balance before we write.
func (r *WalletRepository) GetByIDForUpdate(ctx context.Context, id string) (*domain.Wallet, error) {
	row := r.db.QueryRow(ctx,
		`SELECT id, balance, created_at, updated_at FROM wallets WHERE id = $1 FOR UPDATE`,
		id,
	)
	return scanWallet(row)
}

// GetByID fetches a wallet without locking (read-only).
func (r *WalletRepository) GetByID(ctx context.Context, id string) (*domain.Wallet, error) {
	row := r.db.QueryRow(ctx,
		`SELECT id, balance, created_at, updated_at FROM wallets WHERE id = $1`,
		id,
	)
	return scanWallet(row)
}

// UpdateBalance sets a wallet's balance. Must be called inside a transaction
// that already holds the row lock via GetByIDForUpdate.
func (r *WalletRepository) UpdateBalance(ctx context.Context, walletID string, newBalance int64) error {
	tag, err := r.db.Exec(ctx,
		`UPDATE wallets SET balance = $1, updated_at = NOW() WHERE id = $2`,
		newBalance, walletID,
	)
	if err != nil {
		return fmt.Errorf("update balance: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return domain.ErrWalletNotFound
	}
	return nil
}

func scanWallet(row pgx.Row) (*domain.Wallet, error) {
	var w domain.Wallet
	err := row.Scan(&w.ID, &w.Balance, &w.CreatedAt, &w.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, domain.ErrWalletNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("scan wallet: %w", err)
	}
	return &w, nil
}

// TransferRepository handles transfer persistence.
type TransferRepository struct{ db DBTX }

func NewTransferRepository(db DBTX) *TransferRepository {
	return &TransferRepository{db: db}
}

func (r *TransferRepository) Create(ctx context.Context, t *domain.Transfer) error {
	_, err := r.db.Exec(ctx,
		`INSERT INTO transfers (id, idempotency_key, from_wallet_id, to_wallet_id, amount, status, created_at, updated_at)
		 VALUES ($1, $2, $3, $4, $5, $6, NOW(), NOW())`,
		t.ID, t.IdempotencyKey, t.FromWalletID, t.ToWalletID, t.Amount, t.Status,
	)
	if err != nil {
		return fmt.Errorf("create transfer: %w", err)
	}
	return nil
}

func (r *TransferRepository) UpdateStatus(ctx context.Context, id string, status domain.TransferStatus) error {
	tag, err := r.db.Exec(ctx,
		`UPDATE transfers SET status = $1, updated_at = NOW() WHERE id = $2`,
		status, id,
	)
	if err != nil {
		return fmt.Errorf("update transfer status: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return domain.ErrTransferNotFound
	}
	return nil
}

func (r *TransferRepository) GetByID(ctx context.Context, id string) (*domain.Transfer, error) {
	row := r.db.QueryRow(ctx,
		`SELECT id, idempotency_key, from_wallet_id, to_wallet_id, amount, status, created_at, updated_at
		 FROM transfers WHERE id = $1`,
		id,
	)
	return scanTransfer(row)
}

func scanTransfer(row pgx.Row) (*domain.Transfer, error) {
	var t domain.Transfer
	err := row.Scan(&t.ID, &t.IdempotencyKey, &t.FromWalletID, &t.ToWalletID,
		&t.Amount, &t.Status, &t.CreatedAt, &t.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, domain.ErrTransferNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("scan transfer: %w", err)
	}
	return &t, nil
}

// LedgerRepository handles ledger entry persistence.
type LedgerRepository struct{ db DBTX }

func NewLedgerRepository(db DBTX) *LedgerRepository {
	return &LedgerRepository{db: db}
}

func (r *LedgerRepository) CreateEntries(ctx context.Context, debit, credit *domain.LedgerEntry) error {
	_, err := r.db.Exec(ctx,
		`INSERT INTO ledger_entries (id, wallet_id, transfer_id, type, amount, created_at)
		 VALUES ($1, $2, $3, $4, $5, NOW()), ($6, $7, $8, $9, $10, NOW())`,
		debit.ID, debit.WalletID, debit.TransferID, debit.Type, debit.Amount,
		credit.ID, credit.WalletID, credit.TransferID, credit.Type, credit.Amount,
	)
	if err != nil {
		return fmt.Errorf("create ledger entries: %w", err)
	}
	return nil
}

// IdempotencyRepository stores and retrieves idempotency records.
type IdempotencyRepository struct{ db DBTX }

func NewIdempotencyRepository(db DBTX) *IdempotencyRepository {
	return &IdempotencyRepository{db: db}
}

// Insert attempts to insert a new idempotency record.
// Returns ErrDuplicateIdempotency if the key already exists (unique constraint).
func (r *IdempotencyRepository) Insert(ctx context.Context, rec *domain.IdempotencyRecord) error {
	_, err := r.db.Exec(ctx,
		`INSERT INTO idempotency_records (key, transfer_id, created_at) VALUES ($1, $2, NOW())`,
		rec.Key, rec.TransferID,
	)
	if err != nil {
		var pgErr *pgconn.PgError
		// 23505 = unique_violation
		if errors.As(err, &pgErr) && pgErr.Code == "23505" {
			return domain.ErrDuplicateIdempotency
		}
		return fmt.Errorf("insert idempotency record: %w", err)
	}
	return nil
}

func (r *IdempotencyRepository) GetByKey(ctx context.Context, key string) (*domain.IdempotencyRecord, error) {
	row := r.db.QueryRow(ctx,
		`SELECT key, transfer_id, created_at FROM idempotency_records WHERE key = $1`,
		key,
	)
	var rec domain.IdempotencyRecord
	err := row.Scan(&rec.Key, &rec.TransferID, &rec.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil // not found is not an error here
	}
	if err != nil {
		return nil, fmt.Errorf("get idempotency record: %w", err)
	}
	return &rec, nil
}
