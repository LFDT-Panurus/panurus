/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package v1

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"testing"
	"time"

	"github.com/LFDT-Panurus/panurus/internal/mock"
	token2 "github.com/LFDT-Panurus/panurus/token"
	fabtokenv1 "github.com/LFDT-Panurus/panurus/token/core/fabtoken/v1"
	fabactions "github.com/LFDT-Panurus/panurus/token/core/fabtoken/v1/actions"
	"github.com/LFDT-Panurus/panurus/token/core/zkatdlog/nogh/v1/crypto/upgrade"
	"github.com/LFDT-Panurus/panurus/token/core/zkatdlog/nogh/v1/setup"
	"github.com/LFDT-Panurus/panurus/token/driver"
	"github.com/LFDT-Panurus/panurus/token/services/identity"
	"github.com/LFDT-Panurus/panurus/token/services/logging"
	"github.com/LFDT-Panurus/panurus/token/token"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func makeTestX509PEM(tb testing.TB, cn string) []byte {
	tb.Helper()
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(tb, err)
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: cn},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &priv.PublicKey, priv)
	require.NoError(tb, err)

	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
}

func typedX509Owner(tb testing.TB, cn string) []byte {
	tb.Helper()
	owner, err := identity.WrapWithType(driver.X509IdentityType, makeTestX509PEM(tb, cn))
	require.NoError(tb, err)

	return owner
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

		s := &IssueService{WalletService: ws}
		err := s.checkSingleUpgradeInputEID(ctx, []token.Token{
			{Owner: []byte("alice"), Type: "USD", Quantity: "10"},
			{Owner: []byte("bob"), Type: "USD", Quantity: "20"},
		})
		require.ErrorIs(t, err, token2.ErrMultipleSenderEIDs)
		assert.NotContains(t, err.Error(), "alice")
		assert.NotContains(t, err.Error(), "bob")
	})

	t.Run("accepts upgrade tokens belonging to the same enrollment ID", func(t *testing.T) {
		ws := &mock.WalletService{}
		ws.GetAuditInfoStub = func(_ context.Context, id driver.Identity) ([]byte, error) {
			return []byte("audit-" + string(id)), nil
		}
		ws.GetEIDAndRHReturns("alice", "", nil)

		s := &IssueService{WalletService: ws}
		err := s.checkSingleUpgradeInputEID(ctx, []token.Token{
			{Owner: []byte("alice-1"), Type: "USD", Quantity: "10"},
			{Owner: []byte("alice-2"), Type: "USD", Quantity: "20"},
		})
		require.NoError(t, err)
	})

	t.Run("reads the X.509 certificate when local audit info is absent", func(t *testing.T) {
		ws := &mock.WalletService{}
		ws.GetAuditInfoReturns(nil, nil)
		s := &IssueService{WalletService: ws}

		err := s.checkSingleUpgradeInputEID(ctx, []token.Token{
			{Owner: typedX509Owner(t, "alice@org1"), Type: "USD", Quantity: "10"},
			{Owner: makeTestX509PEM(t, "bob"), Type: "USD", Quantity: "20"},
		})
		require.ErrorIs(t, err, token2.ErrMultipleSenderEIDs)
		assert.NotContains(t, err.Error(), "alice")
		assert.NotContains(t, err.Error(), "bob")

		idemixOwner, err := identity.WrapWithType(driver.IdemixIdentityType, []byte("nym"))
		require.NoError(t, err)
		err = s.checkSingleUpgradeInputEID(ctx, []token.Token{
			{Owner: idemixOwner, Type: "USD", Quantity: "10"},
			{Owner: typedX509Owner(t, "alice"), Type: "USD", Quantity: "20"},
		})
		require.NoError(t, err)
	})

	t.Run("reads the X.509 certificate when the owner fails the trust check", func(t *testing.T) {
		ws := &mock.WalletService{}
		ws.GetAuditInfoReturns([]byte("audit"), nil)
		ws.GetEIDAndRHReturns("", "", errors.Wrap(identity.ErrUntrustedIdentity, "not chained to owner roots"))
		s := &IssueService{WalletService: ws}

		err := s.checkSingleUpgradeInputEID(ctx, []token.Token{
			{Owner: typedX509Owner(t, "alice@org1"), Type: "USD", Quantity: "10"},
			{Owner: typedX509Owner(t, "alice@org2"), Type: "USD", Quantity: "20"},
		})
		require.NoError(t, err)

		err = s.checkSingleUpgradeInputEID(ctx, []token.Token{
			{Owner: typedX509Owner(t, "alice"), Type: "USD", Quantity: "10"},
			{Owner: typedX509Owner(t, "bob"), Type: "USD", Quantity: "20"},
		})
		require.ErrorIs(t, err, token2.ErrMultipleSenderEIDs)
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

		s := &IssueService{WalletService: ws}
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
		require.ErrorContains(t, err, "storage down")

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
		require.ErrorIs(t, err, context.Canceled)
	})
}

func TestX509OwnerEID(t *testing.T) {
	eID, err := x509OwnerEID(typedX509Owner(t, "alice@org1"))
	require.NoError(t, err)
	assert.Equal(t, "alice", eID)

	eID, err = x509OwnerEID(makeTestX509PEM(t, "bob"))
	require.NoError(t, err)
	assert.Equal(t, "bob", eID)

	idemixOwner, err := identity.WrapWithType(driver.IdemixIdentityType, []byte("nym"))
	require.NoError(t, err)
	_, err = x509OwnerEID(idemixOwner)
	require.ErrorIs(t, err, driver.ErrUnresolvableIdentity)

	_, err = x509OwnerEID([]byte("not-a-certificate"))
	require.ErrorIs(t, err, driver.ErrUnresolvableIdentity)
}

func FuzzX509OwnerEID(f *testing.F) {
	certPEM := makeTestX509PEM(f, "alice@org1")
	idemixOwner, err := identity.WrapWithType(driver.IdemixIdentityType, []byte("nym"))
	require.NoError(f, err)

	f.Add([]byte(nil))
	f.Add([]byte{})
	f.Add([]byte("not-a-valid-identity"))
	f.Add([]byte("-----BEGIN CERTIFICATE-----\ntruncated\n-----END CERTIFICATE-----"))
	f.Add(certPEM)
	f.Add(typedX509Owner(f, "alice@org1"))
	f.Add([]byte(idemixOwner))

	f.Fuzz(func(t *testing.T, data []byte) {
		if _, err := x509OwnerEID(data); err != nil {
			require.ErrorIs(t, err, driver.ErrUnresolvableIdentity)
		}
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
		require.ErrorIs(t, err, token2.ErrMultipleSenderEIDs)
		assert.NotContains(t, err.Error(), "alice")
		assert.NotContains(t, err.Error(), "bob")
	})

	t.Run("rejects multi-EID upgrade of X.509 owners without local audit info", func(t *testing.T) {
		upgradeSvc, opts := makeUpgradeOpts(typedX509Owner(t, "alice"), typedX509Owner(t, "bob"))
		ws := &mock.WalletService{}
		ws.GetAuditInfoReturns(nil, nil)

		s := &IssueService{
			Logger:               logging.MustGetLogger(),
			WalletService:        ws,
			TokensUpgradeService: upgradeSvc,
		}
		_, _, _, err := s.resolveUpgradeIssueParams(ctx, opts, pp)
		require.ErrorIs(t, err, token2.ErrMultipleSenderEIDs)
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

	t.Run("rejects quantity overflow in resolveUpgradeIssueParams", func(t *testing.T) {
		ledgerTokens := []token.LedgerToken{
			{
				ID:     token.ID{TxId: "tx1", Index: 0},
				Format: formatFab32,
				Token:  serializeFabToken([]byte("alice-1"), "0x8000"),
			},
			{
				ID:     token.ID{TxId: "tx2", Index: 0},
				Format: formatFab32,
				Token:  serializeFabToken([]byte("alice-2"), "0x8000"),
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

		s := &IssueService{
			Logger:               logging.MustGetLogger(),
			TokensUpgradeService: upgradeSvc,
		}
		pp16 := &setup.PublicParams{QuantityPrecision: 16}
		_, _, _, err := s.resolveUpgradeIssueParams(ctx, &driver.IssueOptions{
			TokensUpgradeRequest: &driver.TokenUpgradeRequest{
				Challenge: ch,
				Tokens:    ledgerTokens,
				Proof:     proof,
			},
		}, pp16)
		require.ErrorContains(t, err, "overflow")
	})
}
