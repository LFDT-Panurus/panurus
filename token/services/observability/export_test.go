/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package observability

import "github.com/LFDT-Panurus/panurus/token/driver"

// Exported for the external observability_test package.
const CircuitBreakerConfigKey = circuitBreakerConfigKey

var (
	DefaultCircuitBreakerConfig = defaultCircuitBreakerConfig
	NewCircuitBreaker           = newCircuitBreaker
)

// The single-breaker constructors below are used only by tests; production wallets always get
// per-method breakers through the *WithGetter constructors.

func NewOwnerWalletDecorator(base driver.OwnerWallet, m *WalletMetrics, cb *circuitBreaker) *ownerWalletDecorator {
	return &ownerWalletDecorator{base: base, metrics: m, cb: cb}
}

func NewIssuerWalletDecorator(base driver.IssuerWallet, m *WalletMetrics, cb *circuitBreaker) *issuerWalletDecorator {
	return &issuerWalletDecorator{base: base, metrics: m, cb: cb}
}

func NewAuditorWalletDecorator(base driver.AuditorWallet, m *WalletMetrics, cb *circuitBreaker) *auditorWalletDecorator {
	return &auditorWalletDecorator{base: base, metrics: m, cb: cb}
}

func NewCertifierWalletDecorator(base driver.CertifierWallet, m *WalletMetrics, cb *circuitBreaker) *certifierWalletDecorator {
	return &certifierWalletDecorator{base: base, metrics: m, cb: cb}
}
