package domain

import (
	"errors"
	"time"
)

// TransferStatus represents the state machine for a transfer.
type TransferStatus string

const (
	StatusPending   TransferStatus = "PENDING"
	StatusProcessed TransferStatus = "PROCESSED"
	StatusFailed    TransferStatus = "FAILED"
)

// ValidTransitions defines allowed state transitions.
var ValidTransitions = map[TransferStatus][]TransferStatus{
	StatusPending: {StatusProcessed, StatusFailed},
}

// CanTransitionTo checks whether a state transition is valid.
func (s TransferStatus) CanTransitionTo(next TransferStatus) bool {
	allowed, ok := ValidTransitions[s]
	if !ok {
		return false
	}
	for _, a := range allowed {
		if a == next {
			return true
		}
	}
	return false
}

// LedgerEntryType distinguishes debits from credits.
type LedgerEntryType string

const (
	EntryDebit  LedgerEntryType = "DEBIT"
	EntryCredit LedgerEntryType = "CREDIT"
)

// Wallet represents an account with a balance.
type Wallet struct {
	ID        string
	Balance   int64 // stored in minor units (e.g. cents) to avoid floating point
	CreatedAt time.Time
	UpdatedAt time.Time
}

// Transfer is the core transfer entity.
type Transfer struct {
	ID             string
	IdempotencyKey string
	FromWalletID   string
	ToWalletID     string
	Amount         int64
	Status         TransferStatus
	CreatedAt      time.Time
	UpdatedAt      time.Time
}

// LedgerEntry is one side of a double-entry bookkeeping record.
type LedgerEntry struct {
	ID         string
	WalletID   string
	TransferID string
	Type       LedgerEntryType
	Amount     int64
	CreatedAt  time.Time
}

// IdempotencyRecord stores the outcome of a previously completed request.
type IdempotencyRecord struct {
	Key        string
	TransferID string
	CreatedAt  time.Time
}

// Validation errors.
var (
	ErrInsufficientFunds    = errors.New("insufficient funds")
	ErrWalletNotFound       = errors.New("wallet not found")
	ErrTransferNotFound     = errors.New("transfer not found")
	ErrSameWallet           = errors.New("source and destination wallet must differ")
	ErrInvalidAmount        = errors.New("amount must be greater than zero")
	ErrInvalidTransition    = errors.New("invalid state transition")
	ErrIdempotencyConflict  = errors.New("idempotency key already used with different parameters")
	ErrDuplicateIdempotency = errors.New("duplicate idempotency key")
)

// Validate checks that a transfer request is well-formed before processing.
func ValidateTransferRequest(fromWalletID, toWalletID string, amount int64) error {
	if fromWalletID == toWalletID {
		return ErrSameWallet
	}
	if amount <= 0 {
		return ErrInvalidAmount
	}
	return nil
}
