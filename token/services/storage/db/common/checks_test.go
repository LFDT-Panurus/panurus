/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package common

import (
	"context"
	"testing"

	"github.com/LFDT-Panurus/panurus/token"
	tdriver "github.com/LFDT-Panurus/panurus/token/driver"
	"github.com/LFDT-Panurus/panurus/token/services/network"
	ndriver "github.com/LFDT-Panurus/panurus/token/services/network/driver"
	"github.com/LFDT-Panurus/panurus/token/services/storage/db/driver"
	token2 "github.com/LFDT-Panurus/panurus/token/token"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"
	"github.com/hyperledger-labs/fabric-smart-client/platform/common/utils/collections"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// ChecksService feeds the on-demand plain-message Check API, which both its
// callers and integration tests treat as "any message is an error".
// SeverityInfo findings are documented as expected to resolve on their own (a
// transaction the ledger has not caught up with yet, for example), so they must
// not surface there - a node restart or a slow index would otherwise turn a
// benign condition into a false alarm on every caller.
func TestChecksService_DropsInfoSeverity(t *testing.T) {
	checker := NamedFindingChecker{
		Name: "test checker",
		Checker: func(_ context.Context) ([]Finding, error) {
			return []Finding{
				{Checker: "test checker", Code: CodeTxStatusUnavailable, Severity: SeverityInfo, TxID: "tx-info", Message: "info finding"},
				{Checker: "test checker", Code: CodeTxStatusMismatch, Severity: SeverityWarning, TxID: "tx-warn", Message: "warning finding"},
				{Checker: "test checker", Code: CodeTxStatusMismatch, Severity: SeverityCritical, TxID: "tx-crit", Message: "critical finding"},
			}, nil
		},
	}

	messages, err := NewChecksService([]NamedFindingChecker{checker}).Check(t.Context())
	require.NoError(t, err)
	require.Len(t, messages, 2, "the info-severity finding must be dropped, not just the other two kept")
	assert.Contains(t, messages, Finding{Checker: "test checker", Code: CodeTxStatusMismatch, Severity: SeverityWarning, TxID: "tx-warn", Message: "warning finding"}.String())
	assert.Contains(t, messages, Finding{Checker: "test checker", Code: CodeTxStatusMismatch, Severity: SeverityCritical, TxID: "tx-crit", Message: "critical finding"}.String())
}

// A checker that reports nothing but Info findings must yield zero
// messages, not a slice of empty/zero-value entries - this is what "expect zero
// errors" assertions in production callers and integration tests rely on.
func TestChecksService_AllInfoYieldsNoMessages(t *testing.T) {
	checker := NamedFindingChecker{
		Name: "test checker",
		Checker: func(_ context.Context) ([]Finding, error) {
			return []Finding{
				{Checker: "test checker", Code: CodeTxStatusUnavailable, Severity: SeverityInfo, TxID: "tx-1", Message: "info finding 1"},
				{Checker: "test checker", Code: CodeTxStatusUnavailable, Severity: SeverityInfo, TxID: "tx-2", Message: "info finding 2"},
			}, nil
		},
	}

	messages, err := NewChecksService([]NamedFindingChecker{checker}).Check(t.Context())
	require.NoError(t, err)
	assert.Empty(t, messages)
}

// A checker error must still propagate rather than being swallowed by the
// severity filter.
func TestChecksService_PropagatesCheckerError(t *testing.T) {
	wantErr := assert.AnError
	checker := NamedFindingChecker{
		Name: "test checker",
		Checker: func(_ context.Context) ([]Finding, error) {
			return nil, wantErr
		},
	}

	_, err := NewChecksService([]NamedFindingChecker{checker}).Check(t.Context())
	require.ErrorIs(t, err, wantErr)
}

type stubDriverLedger struct {
	ndriver.Ledger
	vc ndriver.ValidationCode
}

func (l *stubDriverLedger) Status(context.Context, string) (ndriver.ValidationCode, error) {
	return l.vc, nil
}

type stubDriverNetwork struct {
	ndriver.Network
	ledger ndriver.Ledger
}

func (n *stubDriverNetwork) Ledger() (ndriver.Ledger, error) {
	return n.ledger, nil
}

func TestCompareTransactionStatus_Orphan(t *testing.T) {
	checkers := &DefaultCheckers{}
	rec := &driver.TransactionRecord{TxID: "tx-orphan", Status: driver.Orphan}

	for _, allowed := range []ndriver.ValidationCode{network.Unknown, network.Invalid} {
		net := network.NewNetwork(&stubDriverNetwork{ledger: &stubDriverLedger{vc: allowed}}, nil)
		l, err := net.Ledger()
		require.NoError(t, err)

		findings := checkers.compareTransactionStatus(t.Context(), l, rec)
		assert.Empty(t, findings, "Orphan local status with ledger status %d must not produce a finding", allowed)
	}

	for _, mismatched := range []ndriver.ValidationCode{network.Valid, network.Busy} {
		net := network.NewNetwork(&stubDriverNetwork{ledger: &stubDriverLedger{vc: mismatched}}, nil)
		l, err := net.Ledger()
		require.NoError(t, err)

		findings := checkers.compareTransactionStatus(t.Context(), l, rec)
		require.Len(t, findings, 1, "Orphan local status with ledger status %d must produce a finding", mismatched)
		assert.Equal(t, CodeTxStatusMismatch, findings[0].Code)
		assert.Equal(t, SeverityCritical, findings[0].Severity)
		assert.Equal(t, "tx-orphan", findings[0].TxID)
	}
}

type stubTokensService struct {
	tdriver.TokensService
	recipients []tdriver.Identity
}

func (s *stubTokensService) Deobfuscate(context.Context, tdriver.TokenOutput, tdriver.TokenOutputMetadata) (*token2.Token, tdriver.Identity, []tdriver.Identity, token2.Format, error) {
	return &token2.Token{}, nil, s.recipients, "fmt", nil
}

type stubDeserializer struct {
	tdriver.Deserializer
}

func (stubDeserializer) GetOwnerVerifier(context.Context, tdriver.Identity) (tdriver.Verifier, error) {
	return nil, errors.New("unverifiable")
}

type stubVault struct {
	tdriver.Vault
}

func (stubVault) CertificationStorage() tdriver.CertificationStorage { return nil }

type stubVaultProvider struct{}

func (stubVaultProvider) Vault(string, string, string) (tdriver.Vault, error) {
	return stubVault{}, nil
}

type stubPPM struct {
	tdriver.PublicParamsManager
}

func (stubPPM) PublicParameters() tdriver.PublicParameters { return nil }

type stubTMS struct {
	tdriver.TokenManagerService
	ts tdriver.TokensService
}

func (s *stubTMS) TokensService() tdriver.TokensService { return s.ts }
func (s *stubTMS) TokensUpgradeService() tdriver.TokensUpgradeService {
	return nil
}
func (s *stubTMS) Deserializer() tdriver.Deserializer         { return stubDeserializer{} }
func (s *stubTMS) IdentityProvider() tdriver.IdentityProvider { return nil }
func (s *stubTMS) PublicParamsManager() tdriver.PublicParamsManager {
	return stubPPM{}
}
func (s *stubTMS) WalletService() tdriver.WalletService               { return nil }
func (s *stubTMS) Vault() tdriver.Vault                               { return stubVault{} }
func (s *stubTMS) Authorization() tdriver.Authorization               { return nil }
func (s *stubTMS) Configuration() tdriver.Configuration               { return nil }
func (s *stubTMS) CertificationService() tdriver.CertificationService { return nil }
func (s *stubTMS) Validator() (tdriver.Validator, error) {
	return nil, nil
}

func TestCheckSpendability_AggregatesUnverifiableRecipients(t *testing.T) {
	tms, err := token.NewManagementService(
		token.TMSID{Network: "n", Channel: "c", Namespace: "ns"},
		&stubTMS{ts: &stubTokensService{recipients: []tdriver.Identity{[]byte("r1"), []byte("r2")}}},
		nil, stubVaultProvider{}, nil, nil,
	)
	require.NoError(t, err)

	sigService := token.NewSignatureService(stubDeserializer{}, nil)
	supported := collections.NewSet[token2.Format]("fmt")
	tok := &token2.LedgerToken{
		ID:     token2.ID{TxId: "tx-multi", Index: 0},
		Format: "fmt",
	}

	findings := checkSpendability(t.Context(), tms.TokensService(), sigService, supported, tok)
	require.Len(t, findings, 1, "multiple unverifiable recipients for one token must aggregate into a single finding")
	assert.Equal(t, CodeTokenRecipientUnverifiable, findings[0].Code)
	assert.Equal(t, SeverityCritical, findings[0].Severity)
	assert.Equal(t, "tx-multi", findings[0].TxID)
	assert.Contains(t, findings[0].Message, tdriver.Identity("r1").String())
	assert.Contains(t, findings[0].Message, tdriver.Identity("r2").String())
}
