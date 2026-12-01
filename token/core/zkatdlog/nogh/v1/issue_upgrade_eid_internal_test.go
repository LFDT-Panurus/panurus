/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package v1

import (
	"context"
	"testing"

	fabtokenv1 "github.com/LFDT-Panurus/panurus/token/core/fabtoken/v1"
	fabactions "github.com/LFDT-Panurus/panurus/token/core/fabtoken/v1/actions"
	"github.com/LFDT-Panurus/panurus/token/core/zkatdlog/nogh/v1/crypto/upgrade"
	"github.com/LFDT-Panurus/panurus/token/core/zkatdlog/nogh/v1/setup"
	"github.com/LFDT-Panurus/panurus/token/driver"
	"github.com/LFDT-Panurus/panurus/token/driver/mock"
	"github.com/LFDT-Panurus/panurus/token/services/logging"
	"github.com/LFDT-Panurus/panurus/token/token"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type stubOwnerEIDResolver func(owner driver.Identity) (string, error)

func (f stubOwnerEIDResolver) ResolveOwnerEnrollmentID(owner driver.Identity) (string, error) {
	return f(owner)
}

func TestCheckSingleUpgradeInputEID(t *testing.T) {
	ctx := t.Context()

	t.Run("rejects upgrade tokens belonging to different enrollment IDs without leaking plaintext EIDs", func(t *testing.T) {
		ws := &mock.WalletService{}
		ws.GetAuditInfoStub = func(_ context.Context, id driver.Identity) ([]byte, error) {
			return []byte("audit-" + string(id)), nil
		}
		ws.GetEIDAndRHStub = func(_ context.Context, id driver.Identity, _ []byte) (string, string, error) {
			return string(id), "", nil
		}

		s := &IssueService{
			Logger:        logging.MustGetLogger(),
			WalletService: ws,
		}
		err := s.checkSingleUpgradeInputEID(ctx, []token.Token{
			{Owner: []byte("alice"), Type: "USD", Quantity: "10"},
			{Owner: []byte("bob"), Type: "USD", Quantity: "20"},
		})
		require.ErrorIs(t, err, driver.ErrMultipleSenderEIDs)
		assert.Contains(t, err.Error(), "multiple enrollment IDs")
		assert.NotContains(t, err.Error(), "alice")
		assert.NotContains(t, err.Error(), "bob")
	})

	t.Run("accepts upgrade tokens belonging to the same enrollment ID", func(t *testing.T) {
		ws := &mock.WalletService{}
		ws.GetAuditInfoStub = func(_ context.Context, id driver.Identity) ([]byte, error) {
			return []byte("audit-" + string(id)), nil
		}
		ws.GetEIDAndRHReturns("alice", "", nil)

		s := &IssueService{
			Logger:        logging.MustGetLogger(),
			WalletService: ws,
		}
		err := s.checkSingleUpgradeInputEID(ctx, []token.Token{
			{Owner: []byte("alice-1"), Type: "USD", Quantity: "10"},
			{Owner: []byte("alice-2"), Type: "USD", Quantity: "20"},
		})
		require.NoError(t, err)
	})

	t.Run("falls back to injected OwnerEnrollmentIDResolver when local audit info is absent", func(t *testing.T) {
		ws := &mock.WalletService{}
		ws.GetAuditInfoReturns(nil, nil)

		resolver := stubOwnerEIDResolver(func(owner driver.Identity) (string, error) {
			switch string(owner) {
			case "x509-alice":
				return "alice", nil
			case "x509-bob":
				return "bob", nil
			default:
				return "", errors.Wrap(driver.ErrUnresolvableIdentity, "unsupported type")
			}
		})

		s := &IssueService{
			Logger:                    logging.MustGetLogger(),
			WalletService:             ws,
			OwnerEnrollmentIDResolver: resolver,
		}

		// Distinct EIDs via resolver must be rejected without leaking EIDs.
		err := s.checkSingleUpgradeInputEID(ctx, []token.Token{
			{Owner: []byte("x509-alice"), Type: "USD", Quantity: "10"},
			{Owner: []byte("x509-bob"), Type: "USD", Quantity: "20"},
		})
		require.ErrorIs(t, err, driver.ErrMultipleSenderEIDs)
		assert.NotContains(t, err.Error(), "alice")
		assert.NotContains(t, err.Error(), "bob")

		// Unresolvable non-X.509 owner mixed with one resolved owner is skipped.
		err = s.checkSingleUpgradeInputEID(ctx, []token.Token{
			{Owner: []byte("idemix-unknown"), Type: "USD", Quantity: "10"},
			{Owner: []byte("x509-alice"), Type: "USD", Quantity: "20"},
		})
		require.NoError(t, err)
	})

	t.Run("skips pre-upgrade tokens without local audit info or with unresolvable identity", func(t *testing.T) {
		ws := &mock.WalletService{}
		ws.GetAuditInfoStub = func(_ context.Context, id driver.Identity) ([]byte, error) {
			if string(id) == "no-audit" {
				return nil, nil
			}

			return []byte("audit-" + string(id)), nil
		}
		ws.GetEIDAndRHStub = func(_ context.Context, id driver.Identity, _ []byte) (string, string, error) {
			if string(id) == "legacy" {
				return "", "", errors.Join(driver.ErrUnresolvableIdentity, errors.New("no deserializer"))
			}

			return "alice", "", nil
		}

		s := &IssueService{
			Logger:        logging.MustGetLogger(),
			WalletService: ws,
		}
		err := s.checkSingleUpgradeInputEID(ctx, []token.Token{
			{Owner: []byte("no-audit"), Type: "USD", Quantity: "5"},
			{Owner: []byte("legacy"), Type: "USD", Quantity: "5"},
			{Owner: []byte("alice"), Type: "USD", Quantity: "10"},
		})
		require.NoError(t, err)
	})

	t.Run("propagates storage error and canceled context", func(t *testing.T) {
		ws := &mock.WalletService{}
		ws.GetAuditInfoReturns(nil, errors.New("storage down"))

		s := &IssueService{WalletService: ws}
		err := s.checkSingleUpgradeInputEID(ctx, []token.Token{
			{Owner: []byte("alice"), Type: "USD", Quantity: "10"},
			{Owner: []byte("bob"), Type: "USD", Quantity: "20"},
		})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "storage down")

		canceledCtx, cancel := context.WithCancel(ctx)
		cancel()
		ws2 := &mock.WalletService{}
		ws2.GetAuditInfoReturns([]byte("audit"), nil)
		ws2.GetEIDAndRHReturns("", "", errors.Join(driver.ErrUnresolvableIdentity, context.Canceled))

		s2 := &IssueService{WalletService: ws2}
		err = s2.checkSingleUpgradeInputEID(canceledCtx, []token.Token{
			{Owner: []byte("alice"), Type: "USD", Quantity: "10"},
			{Owner: []byte("bob"), Type: "USD", Quantity: "20"},
		})
		require.Error(t, err)
		assert.ErrorIs(t, err, context.Canceled)
	})
}

func TestResolveUpgradeIssueParams_SingleSenderEID(t *testing.T) {
	ctx := t.Context()

	formatFab32, err := fabtokenv1.SupportedTokenFormat(32)
	require.NoError(t, err)

	serializeFabToken := func(owner []byte, qty string) []byte {
		raw, serErr := (&fabactions.Output{
			Owner:    owner,
			Type:     "USD",
			Quantity: qty,
		}).Serialize()
		require.NoError(t, serErr)

		return raw
	}

	makeUpgradeOpts := func(owner1, owner2 []byte) (*upgrade.Service, *driver.IssueOptions) {
		ledgerTokens := []token.LedgerToken{
			{
				ID:     token.ID{TxId: "tx1", Index: 0},
				Format: formatFab32,
				Token:  serializeFabToken(owner1, "0x0a"),
			},
			{
				ID:     token.ID{TxId: "tx2", Index: 0},
				Format: formatFab32,
				Token:  serializeFabToken(owner2, "0x14"),
			},
		}

		signer := &mock.Signer{}
		signer.SignReturns([]byte("sig"), nil)
		ip := &mock.IdentityProvider{}
		ip.GetSignerReturns(signer, nil)

		verifier := &mock.Verifier{}
		verifier.VerifyReturns(nil)
		deser := &mock.Deserializer{}
		deser.GetOwnerVerifierReturns(verifier, nil)

		upgradeSvc, svcErr := upgrade.NewService(logging.MustGetLogger(), 16, deser, ip, nil, nil)
		require.NoError(t, svcErr)

		ch, chErr := upgradeSvc.NewUpgradeChallenge()
		require.NoError(t, chErr)
		proof, proofErr := upgradeSvc.GenUpgradeProof(ctx, ch, ledgerTokens, nil)
		require.NoError(t, proofErr)

		issuerWallet := &mock.IssuerWallet{}
		issuerWallet.GetIssuerIdentityReturns(driver.Identity("issuer"), nil)

		return upgradeSvc, &driver.IssueOptions{
			TokensUpgradeRequest: &driver.TokenUpgradeRequest{
				Challenge: ch,
				Tokens:    ledgerTokens,
				Proof:     proof,
			},
			Wallet: issuerWallet,
		}
	}

	pp := &setup.PublicParams{QuantityPrecision: 64}

	t.Run("rejects multi-EID upgrade through resolveUpgradeIssueParams without leaking EIDs", func(t *testing.T) {
		upgradeSvc, opts := makeUpgradeOpts([]byte("alice"), []byte("bob"))
		ws := &mock.WalletService{}
		ws.GetAuditInfoStub = func(_ context.Context, id driver.Identity) ([]byte, error) {
			return []byte("audit-" + string(id)), nil
		}
		ws.GetEIDAndRHStub = func(_ context.Context, id driver.Identity, _ []byte) (string, string, error) {
			return string(id), "", nil
		}

		s := &IssueService{
			Logger:               logging.MustGetLogger(),
			WalletService:        ws,
			TokensUpgradeService: upgradeSvc,
		}
		_, _, _, err := s.resolveUpgradeIssueParams(ctx, opts, pp)
		require.ErrorIs(t, err, driver.ErrMultipleSenderEIDs)
		assert.NotContains(t, err.Error(), "alice")
		assert.NotContains(t, err.Error(), "bob")
	})

	t.Run("rejects multi-EID upgrade via injected OwnerEnrollmentIDResolver when local audit info is absent", func(t *testing.T) {
		upgradeSvc, opts := makeUpgradeOpts([]byte("alice"), []byte("bob"))
		ws := &mock.WalletService{}
		ws.GetAuditInfoReturns(nil, nil)

		s := &IssueService{
			Logger:               logging.MustGetLogger(),
			WalletService:        ws,
			TokensUpgradeService: upgradeSvc,
			OwnerEnrollmentIDResolver: stubOwnerEIDResolver(func(owner driver.Identity) (string, error) {
				return string(owner), nil
			}),
		}
		_, _, _, err := s.resolveUpgradeIssueParams(ctx, opts, pp)
		require.ErrorIs(t, err, driver.ErrMultipleSenderEIDs)
		assert.NotContains(t, err.Error(), "alice")
		assert.NotContains(t, err.Error(), "bob")
	})

	t.Run("accepts same-EID upgrade through resolveUpgradeIssueParams", func(t *testing.T) {
		upgradeSvc, opts := makeUpgradeOpts([]byte("alice-1"), []byte("alice-2"))
		ws := &mock.WalletService{}
		ws.GetAuditInfoStub = func(_ context.Context, id driver.Identity) ([]byte, error) {
			return []byte("audit-" + string(id)), nil
		}
		ws.GetEIDAndRHReturns("alice", "", nil)

		s := &IssueService{
			Logger:               logging.MustGetLogger(),
			WalletService:        ws,
			TokensUpgradeService: upgradeSvc,
		}
		issuerID, typ, values, err := s.resolveUpgradeIssueParams(ctx, opts, pp)
		require.NoError(t, err)
		assert.Equal(t, driver.Identity("issuer"), issuerID)
		assert.Equal(t, token.Type("USD"), typ)
		assert.Equal(t, []uint64{30}, values)
	})
}
