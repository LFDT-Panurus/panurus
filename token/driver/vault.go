/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package driver

import (
	"context"
	"errors"
	"math/big"
	"time"

	"github.com/LFDT-Panurus/panurus/token/token"
)

// ErrTokenNotFound is the sentinel WhoDeletedTokens wraps its returned error
// with when a requested id has no snapshot in the local store at all - as
// opposed to any other failure (a connection error, a timeout) that kept the
// query from answering. A caller that needs to tell "genuinely absent" apart
// from "could not find out" must check for this with errors.Is rather than
// treat every non-nil error the same way.
var ErrTokenNotFound = errors.New("token not found")

type QueryCallbackFunc func(*token.ID, []byte) error

type QueryCallback2Func func(*token.ID, string, []byte, []byte) error

// TxStatus is the status of a transaction
type TxStatus = int

const (
	// Unknown is the status of a transaction that is unknown
	Unknown TxStatus = iota
	// Pending is the status of a transaction that has been submitted to the ledger
	Pending
	// Confirmed is the status of a transaction that has been confirmed by the ledger
	Confirmed
	// Deleted is the status of a transaction that has been deleted due to a failure to commit
	Deleted
	// Orphan is the status of a transaction that never reached the ledger (e.g. broadcast failure, mempool drop)
	Orphan
)

// Iterator produces a sequence of elements one at a time, lazily: an element is only
// computed on the call to Next that yields it. It is declared here, rather than
// aliased from an iterator library, so that the token API carries no iterator
// dependency. It matches the Iterator interface of common iterator packages, so
// their implementations satisfy it as they are.
type Iterator[V any] interface {
	// Next returns the next element, or the zero value once the iterator is
	// exhausted. Whether exhaustion is signaled by a nil pointer or by a zero value
	// alongside a nil error depends on the concrete iterator; see its doc comment.
	Next() (V, error)
	// Close releases resources occupied by the iterator. It must be called once the
	// caller is done reading, even after an error or a partial read.
	Close()
}

//go:generate counterfeiter -o ../../internal/mock/token/driver/mock/uti.go -fake-name UnspentTokensIterator . UnspentTokensIterator
type UnspentTokensIterator = Iterator[*token.UnspentToken]

type SpendableTokensIterator = Iterator[*token.UnspentTokenInWallet]

type UnsupportedTokensIterator = Iterator[*token.LedgerToken]

type LedgerTokensIterator = Iterator[*token.LedgerToken]

type IssuedTokensIterator = Iterator[*token.IssuedToken]

// Vault defines the interface for accessing the token vault, which stores tokens and their certifications.
// It provides a QueryEngine for querying the ledger and a CertificationStorage for managing certifications.
//
//go:generate counterfeiter -o ../../internal/mock/token/driver/mock/vault.go -fake-name Vault . Vault
type Vault interface {
	// QueryEngine returns an instance of the QueryEngine interface for querying the ledger.
	QueryEngine() QueryEngine
	// CertificationStorage returns an instance of the CertificationStorage interface for managing token certifications.
	CertificationStorage() CertificationStorage
}

// CertificationStorage provides methods for storing and checking the existence of token certifications.
//
//go:generate counterfeiter -o ../../internal/mock/token/driver/mock/certification_storage.go -fake-name CertificationStorage . CertificationStorage
type CertificationStorage interface {
	// Exists checks if a certification exists for the specified token ID.
	Exists(ctx context.Context, id *token.ID) bool
	// Store saves the provided certifications for the given token IDs.
	Store(ctx context.Context, certifications map[*token.ID][]byte) error
}

// QueryEngine provides a read-only interface for querying token-related data from the ledger.
// It allows for checking transaction status, ownership, and retrieving unspent tokens.
//
//go:generate counterfeiter -o ../../internal/mock/token/driver/mock/qe.go -fake-name QueryEngine . QueryEngine
type QueryEngine interface {
	// IsPending checks if the transaction associated with the given token ID is still pending.
	IsPending(ctx context.Context, id *token.ID) (bool, error)
	// GetStatus returns the execution status of a specific transaction.
	GetStatus(ctx context.Context, txID string) (TxStatus, string, error)
	// IsMine checks if a specific token is owned by any wallet known to the service.
	IsMine(ctx context.Context, id *token.ID) (bool, error)
	// UnspentTokensIterator returns an iterator to traverse all unspent tokens on the ledger.
	UnspentTokensIterator(ctx context.Context) (UnspentTokensIterator, error)
	// UnspentLedgerTokensIteratorBy returns an iterator to traverse all unspent ledger tokens.
	UnspentLedgerTokensIteratorBy(ctx context.Context) (LedgerTokensIterator, error)
	// UnspentTokensIteratorBy returns an iterator over unspent tokens owned by a specific wallet and optionally filtered by token type.
	UnspentTokensIteratorBy(ctx context.Context, walletID string, tokenType token.Type) (UnspentTokensIterator, error)
	// ListAuditTokens returns the audited token data for the specified token IDs.
	// The result is in order of ids meaning that the first token correspond to the first id and so on.
	ListAuditTokens(ctx context.Context, ids ...*token.ID) ([]*token.Token, error)
	// ListHistoryIssuedTokens returns an iterator over all tokens issued by the service.
	ListHistoryIssuedTokens(ctx context.Context) (IssuedTokensIterator, error)
	// PublicParams returns the serialized public parameters used by the driver.
	PublicParams(ctx context.Context) ([]byte, error)
	// PublicParamsByHash returns the serialized public parameters whose hash matches the passed one.
	// It returns an error if no public parameters are stored for that hash.
	PublicParamsByHash(ctx context.Context, hash PPHash) ([]byte, error)
	// PublicParamsHashes returns the hashes of every public parameters version stored so far,
	// most recently stored first. Drivers use it to trace a token back to the public parameters
	// that produced its format, for example when upgrading tokens whose format changed.
	PublicParamsHashes(ctx context.Context) ([]PPHash, error)
	// GetTokenMetadata retrieves the private information (metadata) for the given token IDs.
	GetTokenMetadata(ctx context.Context, ids []*token.ID) ([][]byte, error)
	// GetTokenOutputs retrieves the raw token outputs as stored on the ledger for the specified token IDs.
	GetTokenOutputs(ctx context.Context, ids []*token.ID, callback QueryCallbackFunc) error
	// GetTokenOutputsAndMeta retrieves both the raw token outputs and their metadata for the specified token IDs.
	GetTokenOutputsAndMeta(ctx context.Context, ids []*token.ID) ([][]byte, [][]byte, []token.Format, error)
	// GetTokens returns the de-obfuscated token data for the specified token IDs.
	GetTokens(ctx context.Context, inputs ...*token.ID) ([]*token.Token, error)
	// WhoDeletedTokens identifies which transaction deleted the specified tokens.
	// An id with no local snapshot at all fails with an error wrapping
	// ErrTokenNotFound; any other error means the query could not answer.
	WhoDeletedTokens(ctx context.Context, inputs ...*token.ID) ([]string, []bool, error)
	// Balance calculates the total value of unspent tokens of a specific type owned by a wallet.
	// The result is returned as a *big.Int to support arbitrary precision and prevent overflow.
	Balance(ctx context.Context, id string, tokenType token.Type) (*big.Int, error)
	// IssuedBalance returns the sum of the quantities of the tokens issued by this node,
	// filtered by the passed options. The result is returned as a *big.Int to support
	// arbitrary precision and prevent overflow.
	IssuedBalance(ctx context.Context, opts IssuerBalanceQuery) (*big.Int, error)
	// RedeemedBalance returns the sum of the quantities of the tokens redeemed against
	// an issuer known to this node, filtered by the passed options. The result is
	// returned as a *big.Int to support arbitrary precision and prevent overflow.
	RedeemedBalance(ctx context.Context, opts IssuerBalanceQuery) (*big.Int, error)
}

// IssuerBalanceQuery defines the filtering options for computing issuer balances
// (issued and redeemed sums) over the token store.
type IssuerBalanceQuery struct {
	// TokenType optionally restricts the sum to a single token type. An empty type means all types.
	TokenType token.Type
	// From, when set, restricts the sum to tokens stored at or after this time.
	From *time.Time
	// To, when set, restricts the sum to tokens stored at or before this time.
	To *time.Time
}

//go:generate counterfeiter -o ../../internal/mock/token/driver/mock/token_vault.go -fake-name TokenVault . TokenVault

type TokenVault interface {
	IsPending(ctx context.Context, id *token.ID) (bool, error)
	GetTokenOutputsAndMeta(ctx context.Context, ids []*token.ID) ([][]byte, [][]byte, []token.Format, error)
	GetTokenOutputs(ctx context.Context, ids []*token.ID, callback QueryCallbackFunc) error
	UnspentTokensIteratorBy(ctx context.Context, id string, tokenType token.Type) (UnspentTokensIterator, error)
	ListHistoryIssuedTokens(ctx context.Context) (IssuedTokensIterator, error)
	PublicParams(ctx context.Context) ([]byte, error)
	Balance(ctx context.Context, id string, tokenType token.Type) (*big.Int, error)
}

//go:generate counterfeiter -o ../../internal/mock/token/driver/mock/ledger_token.go -fake-name LedgerToken . LedgerToken

// LedgerToken is a token as read back from the ledger.
//
//nolint:iface // See the note on Input: same method set, different concept, separate mocks.
type LedgerToken interface {
	GetOwner() []byte
}

//go:generate counterfeiter -o ../../internal/mock/token/driver/mock/token_certification_storage.go -fake-name TokenCertificationStorage . TokenCertificationStorage

type TokenCertificationStorage interface {
	GetCertifications(ctx context.Context, ids []*token.ID) ([][]byte, error)
}
