/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package token

import (
	"context"
	"errors"

	"github.com/LFDT-Panurus/panurus/token/token"
)

var (
	// SelectorInsufficientFunds is returned when funds are not sufficient to cover the request
	//lint:ignore ST1012 exported name is part of the public API
	//nolint:staticcheck // ST1012: exported name is part of the public API
	SelectorInsufficientFunds = errors.New("insufficient funds")
	// SelectorSufficientButLockedFunds is returned when funds are sufficient to cover the request, but some tokens are locked
	// by other transactions
	//lint:ignore ST1012 exported name is part of the public API
	//nolint:staticcheck // ST1012: exported name is part of the public API
	SelectorSufficientButLockedFunds = errors.New("sufficient but partially locked funds")
	// SelectorSufficientButNotCertifiedFunds is returned when funds are sufficient to cover the request, but some tokens
	// are not yet certified and therefore cannot be used.
	//lint:ignore ST1012 exported name is part of the public API
	//nolint:staticcheck // ST1012: exported name is part of the public API
	SelectorSufficientButNotCertifiedFunds = errors.New("sufficient but partially not certified")
	// SelectorSufficientFundsButConcurrencyIssue is returned when funds are sufficient to cover the request, but
	// concurrency issues does not make some of the selected tokens available.
	//lint:ignore ST1012 exported name is part of the public API
	//nolint:staticcheck // ST1012: exported name is part of the public API
	SelectorSufficientFundsButConcurrencyIssue = errors.New("sufficient funds but concurrency issue")
	// SelectorRateLimited is the contract error returned (directly or wrapped) to deny a
	// selection for policy reasons such as rate limiting or quota.
	// Both the simple and sherdlock selectors detect it via errors.Is and abort the
	// selection immediately, returning the error to the caller instead of retrying.
	// Panurus ships an opt-in per-wallet limiter that returns it, see
	// token/internal/selector/ratelimit and the token.selector.rateLimit* configuration
	// keys; it is disabled by default and can only be enabled from configuration.
	// Applications that would rather reuse their own infrastructure (e.g. a Redis-backed
	// limiter) can return this error from a custom TokenLockStore, the lock store of the
	// sherdlock selector; see docs/security/selector_resource_limits.md.
	//lint:ignore ST1012 exported name is part of the public API
	//nolint:staticcheck // ST1012: exported name is part of the public API
	SelectorRateLimited = errors.New("selection rate limit exceeded")
)

// OwnerFilter tells if a passed identity is recognized
type OwnerFilter interface {
	// ID is the wallet identifier of the owner
	ID() string
}

// Selector is the interface of token selectors
//
//go:generate counterfeiter -o mock/selector.go -fake-name Selector . Selector
type Selector interface {
	// Select returns the list of token identifiers where
	// 1. The owner match the passed owner filter.
	// 2. The type is equal to the passed token type.
	// 3. The sum of amount in each token is at least the passed quantity.
	// Quantity is a string in decimal format
	// Notice that, the quantity selected might exceed the quantity requested due to the amounts
	// stored in each token.
	Select(ctx context.Context, ownerFilter OwnerFilter, q string, tokenType token.Type) ([]*token.ID, token.Quantity, error)
	// Close closes the selector and releases its memory/cpu resources
	Close() error
}
