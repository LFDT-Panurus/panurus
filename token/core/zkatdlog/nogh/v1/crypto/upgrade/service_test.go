/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package upgrade_test

import (
	"testing"

	"github.com/LFDT-Panurus/panurus/internal/mock/token/core/zkatdlog/nogh/v1/crypto/upgrade/mock"
	mock2 "github.com/LFDT-Panurus/panurus/internal/mock/token/driver/mock"
	v1 "github.com/LFDT-Panurus/panurus/token/core/fabtoken/v1"
	"github.com/LFDT-Panurus/panurus/token/core/fabtoken/v1/actions"
	"github.com/LFDT-Panurus/panurus/token/core/zkatdlog/nogh/v1/crypto/upgrade"
	"github.com/LFDT-Panurus/panurus/token/driver"
	"github.com/LFDT-Panurus/panurus/token/token"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestTokensService_UpgradeSupportedTokenFormatList pins UpgradeSupportedTokenFormatList to
// exactly the fabtoken precisions strictly greater than maxPrecision. Those are the only
// precisions token.TokensService cannot already support directly (see the Service doc
// comment in service.go), so they are the only ones that legitimately need the
// issuer-mediated upgrade path. Formats at or below maxPrecision must be absent here.
func TestTokensService_UpgradeSupportedTokenFormatList(t *testing.T) {
	format32, err := v1.SupportedTokenFormat(32)
	require.NoError(t, err)
	format64, err := v1.SupportedTokenFormat(64)
	require.NoError(t, err)

	tests := []struct {
		maxPrecision uint64
		expected     []token.Format
	}{
		{maxPrecision: 16, expected: []token.Format{format32, format64}},
		{maxPrecision: 32, expected: []token.Format{format64}},
		{maxPrecision: 64, expected: nil},
	}

	for _, tt := range tests {
		ts, err := upgrade.NewService(nil, tt.maxPrecision, nil, nil, nil, nil)
		require.NoError(t, err)
		assert.ElementsMatch(t, tt.expected, ts.UpgradeSupportedTokenFormatList)
	}
}

func TestTokensService_NewUpgradeChallenge(t *testing.T) {
	ts, err := upgrade.NewService(nil, 16, nil, nil, nil, nil)
	require.NoError(t, err)
	challenge, err := ts.NewUpgradeChallenge()
	require.NoError(t, err)
	assert.Len(t, challenge, upgrade.ChallengeSize)

	// Test with different maxPrecision
	ts32, err := upgrade.NewService(nil, 32, nil, nil, nil, nil)
	require.NoError(t, err)
	require.NotNil(t, ts32)

	ts64, err := upgrade.NewService(nil, 64, nil, nil, nil, nil)
	require.NoError(t, err)
	require.NotNil(t, ts64)
}

func TestTokensService_GenUpgradeProof(t *testing.T) {
	ts, err := upgrade.NewService(nil, 16, nil, nil, nil, nil)
	require.NoError(t, err)
	ch, err := ts.NewUpgradeChallenge()
	require.NoError(t, err)

	invalidTokens := []token.LedgerToken{{
		ID:            token.ID{TxId: "tx1", Index: 1},
		Token:         []byte("token1"),
		TokenMetadata: []byte("meta1"),
		Format:        token.Format("token format1"),
	}}
	fabtokenOutput := actions.Output{
		Owner:    []byte("owner1"),
		Type:     "token type",
		Quantity: "10",
	}
	fabtokenOutputRaw, err := fabtokenOutput.Serialize()
	require.NoError(t, err)
	formatFabtoken16, err := v1.SupportedTokenFormat(16)
	require.NoError(t, err)
	validTokens := []token.LedgerToken{{
		ID:            token.ID{TxId: "tx1", Index: 1},
		Token:         fabtokenOutputRaw,
		TokenMetadata: nil,
		Format:        formatFabtoken16,
	}}

	nilgetIdentityProvider := func() upgrade.IdentityProvider {
		return nil
	}
	tests := []struct {
		name                string
		ch                  driver.TokensUpgradeChallenge
		ledgerTokens        []token.LedgerToken
		witness             driver.TokensUpgradeWitness
		wantErr             bool
		errMsg              string
		expected            func() driver.TokensUpgradeProof
		getIdentityProvider func() upgrade.IdentityProvider
	}{
		{
			name:                "challenge size mismatch",
			ch:                  []byte{0, 1, 2},
			wantErr:             true,
			errMsg:              "invalid challenge size, got [3], expected [32]",
			getIdentityProvider: nilgetIdentityProvider,
		},
		{
			name:                "no ledger tokens",
			ch:                  ch,
			wantErr:             true,
			errMsg:              "no ledger tokens provided",
			getIdentityProvider: nilgetIdentityProvider,
		},
		{
			name:                "no witness",
			ch:                  ch,
			witness:             []byte{0, 1, 2},
			ledgerTokens:        invalidTokens,
			wantErr:             true,
			errMsg:              "proof witness not expected",
			getIdentityProvider: nilgetIdentityProvider,
		},
		{
			name:                "unsupported token format",
			ch:                  ch,
			ledgerTokens:        invalidTokens,
			wantErr:             true,
			errMsg:              "failed to process ledgerTokens upgrade request: unsupported token format [token format1]",
			getIdentityProvider: nilgetIdentityProvider,
		},
		{
			name:         "get signer fails",
			ch:           ch,
			ledgerTokens: validTokens,
			wantErr:      true,
			errMsg:       "failed to get identity signer: get signer error",
			getIdentityProvider: func() upgrade.IdentityProvider {
				mip := &mock.IdentityProvider{}
				mip.GetSignerReturns(nil, errors.New("get signer error"))

				return mip
			},
		},
		{
			name:         "signer sign fails",
			ch:           ch,
			ledgerTokens: validTokens,
			wantErr:      true,
			errMsg:       "failed to get signature: sign error",
			getIdentityProvider: func() upgrade.IdentityProvider {
				signer := &mock2.Signer{}
				signer.SignReturns(nil, errors.New("sign error"))
				mip := &mock.IdentityProvider{}
				mip.GetSignerReturns(signer, nil)

				return mip
			},
		},
		{
			name:         "valid",
			ch:           ch,
			ledgerTokens: validTokens,
			wantErr:      false,
			expected: func() driver.TokensUpgradeProof {
				proof := &upgrade.Proof{
					Challenge:  ch,
					Tokens:     validTokens,
					Signatures: []upgrade.Signature{[]byte("a signature")},
				}
				raw, err := proof.Serialize()
				require.NoError(t, err)

				return raw
			},
			getIdentityProvider: func() upgrade.IdentityProvider {
				signer := &mock2.Signer{}
				signer.SignReturns([]byte("a signature"), nil)
				mip := &mock.IdentityProvider{}
				mip.GetSignerReturns(signer, nil)

				return mip
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ts, err := upgrade.NewService(nil, 16, nil, tt.getIdentityProvider(), nil, nil)
			require.NoError(t, err)
			res, err := ts.GenUpgradeProof(t.Context(), tt.ch, tt.ledgerTokens, tt.witness)
			if tt.wantErr {
				require.Error(t, err)
				require.EqualError(t, err, tt.errMsg)
			} else {
				require.NoError(t, err)
				assert.Equal(t, tt.expected(), res)
			}
		})
	}
}

// checkUpgradeProofTC is a single table-driven test case for
// TestTokensService_CheckUpgradeProof.
type checkUpgradeProofTC struct {
	name            string
	ch              driver.TokensUpgradeChallenge
	ledgerTokens    []token.LedgerToken
	proof           func() driver.TokensUpgradeProof
	wantErr         bool
	errMsg          string
	expected        bool
	wantErrProcess  bool
	processErrMsg   string
	getDeserializer func() upgrade.Deserializer
}

func TestTokensService_CheckUpgradeProof(t *testing.T) {
	ts, err := upgrade.NewService(nil, 16, nil, nil, nil, nil)
	require.NoError(t, err)
	ch, err := ts.NewUpgradeChallenge()
	require.NoError(t, err)

	nilDeserializer := func() upgrade.Deserializer {
		return nil
	}
	nilProof := func() driver.TokensUpgradeProof {
		return nil
	}
	invalidTokens := []token.LedgerToken{{
		ID:            token.ID{TxId: "tx1", Index: 1},
		Token:         []byte("token1"),
		TokenMetadata: []byte("meta1"),
		Format:        token.Format("token format1"),
	}}
	fabtokenOutput := actions.Output{
		Owner:    []byte("owner1"),
		Type:     "token type",
		Quantity: "10",
	}
	fabtokenOutputRaw, err := fabtokenOutput.Serialize()
	require.NoError(t, err)
	formatFabtoken16, err := v1.SupportedTokenFormat(16)
	require.NoError(t, err)
	validTokens := []token.LedgerToken{{
		ID:            token.ID{TxId: "tx1", Index: 1},
		Token:         fabtokenOutputRaw,
		TokenMetadata: nil,
		Format:        formatFabtoken16,
	}}

	tests := []checkUpgradeProofTC{
		{
			name:            "challenge size mismatch",
			ch:              []byte{0, 1, 2},
			wantErr:         true,
			errMsg:          "invalid challenge size, got [3], expected [32]",
			getDeserializer: nilDeserializer,
			proof:           nilProof,
		},
		{
			name:            "no ledger tokens provided",
			ch:              ch,
			wantErr:         true,
			errMsg:          "no ledger tokens provided",
			getDeserializer: nilDeserializer,
			proof:           nilProof,
		},
		{
			name:            "no proof provided",
			ch:              ch,
			ledgerTokens:    invalidTokens,
			wantErr:         true,
			errMsg:          "no proof provided",
			getDeserializer: nilDeserializer,
			proof:           nilProof,
		},
		{
			name:         "failed to deserialize proof",
			ch:           ch,
			ledgerTokens: invalidTokens,
			proof: func() driver.TokensUpgradeProof {
				return []byte{1, 2}
			},
			wantErr:         true,
			errMsg:          "failed to deserialize proof: invalid character '\\x01' looking for beginning of value",
			getDeserializer: nilDeserializer,
		},
		{
			name:         "proof with invalid token count",
			ch:           ch,
			ledgerTokens: invalidTokens,
			proof: func() driver.TokensUpgradeProof {
				proof := &upgrade.Proof{}
				raw, err := proof.Serialize()
				require.NoError(t, err)

				return raw
			},
			wantErr:         true,
			errMsg:          "proof with invalid token count",
			getDeserializer: nilDeserializer,
		},
		{
			name:         "proof with invalid challenge",
			ch:           ch,
			ledgerTokens: invalidTokens,
			proof: func() driver.TokensUpgradeProof {
				proof := &upgrade.Proof{
					Challenge:  nil,
					Tokens:     invalidTokens,
					Signatures: nil,
				}
				raw, err := proof.Serialize()
				require.NoError(t, err)

				return raw
			},
			wantErr:         true,
			errMsg:          "proof with invalid challenge",
			getDeserializer: nilDeserializer,
		},
		{
			name:         "proof with invalid number of token signatures",
			ch:           ch,
			ledgerTokens: invalidTokens,
			proof: func() driver.TokensUpgradeProof {
				proof := &upgrade.Proof{
					Challenge:  ch,
					Tokens:     invalidTokens,
					Signatures: nil,
				}
				raw, err := proof.Serialize()
				require.NoError(t, err)

				return raw
			},
			wantErr:         true,
			errMsg:          "proof with invalid number of token signatures",
			getDeserializer: nilDeserializer,
		},
		{
			name:         "tokens do not match at index [0]",
			ch:           ch,
			ledgerTokens: invalidTokens,
			proof: func() driver.TokensUpgradeProof {
				proof := &upgrade.Proof{
					Challenge:  ch,
					Tokens:     validTokens,
					Signatures: []upgrade.Signature{[]byte("a signature")},
				}
				raw, err := proof.Serialize()
				require.NoError(t, err)

				return raw
			},
			wantErr:         true,
			errMsg:          "tokens do not match at index [0]",
			getDeserializer: nilDeserializer,
		},
		{
			name:         "invalid verifier",
			ch:           ch,
			ledgerTokens: validTokens,
			proof: func() driver.TokensUpgradeProof {
				proof := &upgrade.Proof{
					Challenge:  ch,
					Tokens:     validTokens,
					Signatures: []upgrade.Signature{[]byte("a signature")},
				}
				raw, err := proof.Serialize()
				require.NoError(t, err)

				return raw
			},
			wantErr: true,
			errMsg:  "failed to get owner verifier: invalid verifier",
			getDeserializer: func() upgrade.Deserializer {
				d := &mock.Deserializer{}
				d.GetOwnerVerifierReturns(nil, errors.New("invalid verifier"))

				return d
			},
		},
		{
			name:         "invalid signature",
			ch:           ch,
			ledgerTokens: validTokens,
			proof: func() driver.TokensUpgradeProof {
				proof := &upgrade.Proof{
					Challenge:  ch,
					Tokens:     validTokens,
					Signatures: []upgrade.Signature{[]byte("a signature")},
				}
				raw, err := proof.Serialize()
				require.NoError(t, err)

				return raw
			},
			wantErr: true,
			errMsg:  "failed to verify signature at index [0]: invalid signature",
			getDeserializer: func() upgrade.Deserializer {
				v := &mock2.Verifier{}
				v.VerifyReturns(errors.New("invalid signature"))
				d := &mock.Deserializer{}
				d.GetOwnerVerifierReturns(v, nil)

				return d
			},
		},
		{
			name:         "ProcessTokens fails in checkUpgradeProof",
			ch:           ch,
			ledgerTokens: invalidTokens,
			proof: func() driver.TokensUpgradeProof {
				proof := &upgrade.Proof{
					Challenge:  ch,
					Tokens:     invalidTokens,
					Signatures: []upgrade.Signature{[]byte("a signature")},
				}
				raw, err := proof.Serialize()
				require.NoError(t, err)

				return raw
			},
			wantErr:         true,
			errMsg:          "failed to process ledgerTokens: unsupported token format [token format1]",
			getDeserializer: nilDeserializer,
		},
		{
			// validTokens carries the 16-bit fabtoken format, which at maxPrecision=16 is
			// already directly supported by TokensService (see the Service doc comment in
			// service.go) and therefore must NOT be in UpgradeSupportedTokenFormatList: this
			// upgrade path exists only for precisions the TokensService cannot already handle.
			name:         "valid but process fails",
			ch:           ch,
			ledgerTokens: validTokens,
			proof: func() driver.TokensUpgradeProof {
				proof := &upgrade.Proof{
					Challenge:  ch,
					Tokens:     validTokens,
					Signatures: []upgrade.Signature{[]byte("a signature")},
				}
				raw, err := proof.Serialize()
				require.NoError(t, err)

				return raw
			},
			wantErr: false,
			getDeserializer: func() upgrade.Deserializer {
				v := &mock2.Verifier{}
				v.VerifyReturns(nil)
				d := &mock.Deserializer{}
				d.GetOwnerVerifierReturns(v, nil)

				return d
			},
			expected:       true,
			wantErrProcess: true,
			processErrMsg:  "upgrade of unsupported token format [baff495e067aea1a0a5e6a37d72689316c457251e359a6796329761ca3227648] requested",
		},
		{
			// A 32-bit fabtoken exceeds maxPrecision=16, so it is NOT directly supported by
			// TokensService and must go through this issuer-mediated upgrade path instead.
			name: "valid and supported format",
			ch:   ch,
			ledgerTokens: func() []token.LedgerToken {
				format32, _ := v1.SupportedTokenFormat(32)

				return []token.LedgerToken{{
					ID:     token.ID{TxId: "tx1", Index: 1},
					Token:  validTokens[0].Token,
					Format: format32,
				}}
			}(),
			proof: func() driver.TokensUpgradeProof {
				format32, _ := v1.SupportedTokenFormat(32)
				lts := []token.LedgerToken{{
					ID:     token.ID{TxId: "tx1", Index: 1},
					Token:  validTokens[0].Token,
					Format: format32,
				}}
				proof := &upgrade.Proof{
					Challenge:  ch,
					Tokens:     lts,
					Signatures: []upgrade.Signature{[]byte("a signature")},
				}
				raw, err := proof.Serialize()
				require.NoError(t, err)

				return raw
			},
			wantErr: false,
			getDeserializer: func() upgrade.Deserializer {
				v := &mock2.Verifier{}
				v.VerifyReturns(nil)
				d := &mock.Deserializer{}
				d.GetOwnerVerifierReturns(v, nil)

				return d
			},
			expected:       true,
			wantErrProcess: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			runCheckUpgradeProofCase(t, tt)
		})
	}

	t.Run("nil token upgrade request", func(t *testing.T) {
		ts, err := upgrade.NewService(nil, 16, nil, nil, nil, nil)
		require.NoError(t, err)
		_, err = ts.ProcessTokensUpgradeRequest(t.Context(), nil)
		require.Error(t, err)
		require.Contains(t, err.Error(), "nil token upgrade request")
	})

	t.Run("ProcessTokens unsupported format", func(t *testing.T) {
		ts, err := upgrade.NewService(nil, 16, nil, nil, nil, nil)
		require.NoError(t, err)
		_, _, err = ts.ProcessTokens(t.Context(), []token.LedgerToken{{Format: "invalid"}})
		require.Error(t, err)
		require.Contains(t, err.Error(), "unsupported token format [invalid]")
	})
}

// runCheckUpgradeProofCase exercises a single checkUpgradeProofTC: it calls
// CheckUpgradeProof and asserts the expected result/error, then calls
// ProcessTokensUpgradeRequest with the same inputs and asserts its expected
// result/error.
func runCheckUpgradeProofCase(t *testing.T, tt checkUpgradeProofTC) {
	t.Helper()

	ts, err := upgrade.NewService(nil, 16, tt.getDeserializer(), nil, nil, nil)
	require.NoError(t, err)
	proof := tt.proof()
	res, err := ts.CheckUpgradeProof(t.Context(), tt.ch, proof, tt.ledgerTokens)
	if tt.wantErr {
		require.Error(t, err)
		require.EqualError(t, err, tt.errMsg)
	} else {
		require.NoError(t, err)
		assert.Equal(t, tt.expected, res)
	}

	_, err = ts.ProcessTokensUpgradeRequest(t.Context(), &driver.TokenUpgradeRequest{
		Challenge: tt.ch,
		Tokens:    tt.ledgerTokens,
		Proof:     proof,
	})
	if tt.wantErrProcess {
		require.Error(t, err)
		if len(tt.processErrMsg) != 0 {
			require.EqualError(t, err, tt.processErrMsg)
		}
	} else {
		if tt.wantErr {
			require.Error(t, err)
		} else {
			require.NoError(t, err)
		}
	}
}
