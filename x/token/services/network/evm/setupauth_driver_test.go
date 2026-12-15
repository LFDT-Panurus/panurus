/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package evm

// These tests cover the production signing path, evmDriver.authorizeSetupWithLocalIssuer, and the way the
// endorser verifies what it produces. Nothing here is a stand-in for the code under test: the TMS is a
// real *token2.ManagementService, so the signature comes out of a real token2.IssuerWallet and is
// checked by its real SignatureService, whose deserializer is the real zkatdlog one. Only the
// collaborators underneath the TMS are fakes: the wallet service hands out a real ECDSA signer.

import (
	"context"
	"os"
	"testing"

	math "github.com/IBM/mathlib"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"
	"github.com/hyperledger-labs/fabric-smart-client/platform/view/view"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	drivermock "github.com/LFDT-Panurus/panurus/internal/mock"
	token2 "github.com/LFDT-Panurus/panurus/token"
	zkdriver "github.com/LFDT-Panurus/panurus/token/core/zkatdlog/nogh/v1/driver"
	"github.com/LFDT-Panurus/panurus/token/core/zkatdlog/nogh/v1/setup"
	tdriver "github.com/LFDT-Panurus/panurus/token/driver"
	tokenmock "github.com/LFDT-Panurus/panurus/token/mock"
	"github.com/LFDT-Panurus/panurus/x/token/services/network/evm/client"
	"github.com/LFDT-Panurus/panurus/x/token/services/network/evm/eip712"
	"github.com/LFDT-Panurus/panurus/x/token/services/network/evm/endorsement"
	mock "github.com/LFDT-Panurus/panurus/x/token/services/network/evm/internal/mock/client"
	"github.com/LFDT-Panurus/panurus/x/token/services/network/evm/keys"
)

// issuerWalletService is the part of a TMS's wallet service that the signing path reaches: it returns
// an issuer wallet only for an identity this node holds the key of, as the real one does.
type issuerWalletService struct {
	tdriver.WalletService
	held map[string]*testSigner
}

func (w issuerWalletService) IssuerWallet(_ context.Context, id tdriver.WalletLookupID) (tdriver.IssuerWallet, error) {
	identity, ok := id.(tdriver.Identity)
	if !ok {
		return nil, errors.New("wallet lookup by identity only")
	}
	key, ok := w.held[identity.UniqueID()]
	if !ok {
		return nil, errors.Errorf("no issuer wallet for [%s]", identity)
	}
	wallet := &drivermock.IssuerWallet{}
	wallet.GetSignerCalls(func(_ context.Context, signerID tdriver.Identity) (tdriver.Signer, error) {
		if !signerID.Equal(identity) {
			return nil, errors.New("wallet does not own this identity")
		}

		return key.Signer, nil
	})

	return wallet, nil
}

type identityNormalizer struct{}

func (identityNormalizer) Normalize(opt *token2.ServiceOptions) (*token2.ServiceOptions, error) {
	return opt, nil
}

// signerTMS is a real TMS, as this node runs it, over pp, whose issuer wallets are held.
func signerTMS(t *testing.T, tmsID token2.TMSID, pp *setup.PublicParams, held ...*testSigner) *token2.ManagementServiceProvider {
	t.Helper()
	deserializer, err := zkdriver.NewDeserializer(pp)
	require.NoError(t, err)
	byID := map[string]*testSigner{}
	for _, k := range held {
		byID[k.ID.UniqueID()] = k
	}
	ppm := &drivermock.PublicParamsManager{}
	ppm.PublicParametersReturns(pp)

	tms := &drivermock.TokenManagerService{}
	tms.DeserializerReturns(deserializer)
	tms.IdentityProviderReturns(&drivermock.IdentityProvider{})
	tms.WalletServiceReturns(issuerWalletService{held: byID})
	tms.PublicParamsManagerReturns(ppm)

	tmsp := &tokenmock.FakeTokenManagerServiceProvider{}
	tmsp.GetTokenManagerServiceReturns(tms, nil)
	vaults := &tokenmock.VaultProvider{}
	vaults.VaultReturns(&drivermock.Vault{}, nil)

	return token2.NewManagementServiceProvider(nil, tmsp, identityNormalizer{}, vaults, nil, nil)
}

func zkParams(t *testing.T, issuers ...*testSigner) (*setup.PublicParams, []byte) {
	t.Helper()
	ipk, err := os.ReadFile("../../../../../token/core/zkatdlog/nogh/v1/testdata/bn254/idemix/msp/IssuerPublicKey")
	require.NoError(t, err)
	pp, err := setup.Setup(32, ipk, math.BN254)
	require.NoError(t, err)
	ids := make([]tdriver.Identity, 0, len(issuers))
	for _, i := range issuers {
		ids = append(ids, i.ID)
	}
	pp.SetIssuers(ids)
	raw, err := pp.Serialize()
	require.NoError(t, err)

	return pp, raw
}

func newIssuerKey(t *testing.T) *testSigner {
	t.Helper()
	s, err := newECDSASigner()
	require.NoError(t, err)

	return s
}

// chainState is a chain that holds raw at version.
type chainState struct {
	raw     []byte
	version uint64
}

func (c chainState) PublicParams(context.Context) ([]byte, uint64, error) {
	return c.raw, c.version, nil
}

// endorseSetup runs what an endorser does with a setup request: the real SetupDeltaFactory, verifying
// through the signature service of tms, exactly as esp.go wires it.
func endorseSetup(t *testing.T, tms *token2.ManagementService, chain chainState, domain eip712.Domain, req *endorsement.EndorseRequest) error {
	t.Helper()
	factory := endorsement.NewSetupDeltaFactory(zkdriver.PublicParametersDeserializer{}, chain, domain,
		func() (endorsement.IssuerVerifierProvider, error) { return tms.SigService(), nil })
	_, err := factory.Build(t.Context(), req)

	return err
}

func setupRequest(t *testing.T, tmsID token2.TMSID, newRaw []byte, auth *endorsement.SetupAuthorization) *endorsement.EndorseRequest {
	t.Helper()
	req := &endorsement.EndorseRequest{
		Kind:               endorsement.KindSetup,
		PublicParamsRaw:    newRaw,
		TMSID:              tmsID,
		Anchor:             repeatByte(0x11, keys.AnchorLength),
		SetupAuthorization: auth,
	}
	require.NoError(t, req.Validate())

	return req
}

func repeatByte(b byte, n int) string {
	const hexDigits = "0123456789abcdef"
	out := make([]byte, 0, 2*n)
	for range n {
		out = append(out, hexDigits[b>>4], hexDigits[b&0xf])
	}

	return string(out)
}

// TestAuthorizeSetupWithLocalIssuer drives the production signing path against a real TMS and checks
// that what it signs is accepted, or refused, by an endorser that verifies through the same TMS type.
func TestAuthorizeSetupWithLocalIssuer(t *testing.T) {
	tmsID := token2.TMSID{Network: "evm-net", Namespace: "token"}
	domain := eip712.Domain{ChainID: bigInt(testChainID), VerifyingContract: addrOf(0x99)}
	const version = uint64(3)

	issuerA, issuerB, outsider := newIssuerKey(t), newIssuerKey(t), newIssuerKey(t)
	currentPP, currentRaw := zkParams(t, issuerA, issuerB)
	_, newRaw := zkParams(t, issuerA, issuerB, outsider)
	chain := chainState{raw: currentRaw, version: version}
	msg := endorsement.SetupAuthorizationMessage(domain, version, currentRaw, newRaw)

	// authorize runs the driver's setupAuthorizer, then hands the request to an endorser.
	authorize := func(t *testing.T, provider *token2.ManagementServiceProvider) (*endorsement.SetupAuthorization, error) {
		t.Helper()
		d := &evmDriver{tmsProvider: provider}

		return d.authorizeSetupWithLocalIssuer(viewCtx(t), tmsID, msg)
	}
	endorserTMS := func(t *testing.T) *token2.ManagementService {
		t.Helper()
		// The endorser's TMS holds no key; it only verifies.
		ms, err := signerTMS(t, tmsID, currentPP).GetManagementService(token2.WithTMSID(tmsID))
		require.NoError(t, err)

		return ms
	}

	t.Run("a held issuer key signs an authorization that an endorser accepts", func(t *testing.T) {
		auth, err := authorize(t, signerTMS(t, tmsID, currentPP, issuerA))
		require.NoError(t, err)
		assert.Equal(t, []byte(issuerA.ID), auth.Signer)

		require.NoError(t, endorseSetup(t, endorserTMS(t), chain, domain, setupRequest(t, tmsID, newRaw, auth)))
	})

	t.Run("it skips an issuer whose key it does not hold and signs with the next", func(t *testing.T) {
		auth, err := authorize(t, signerTMS(t, tmsID, currentPP, issuerB))
		require.NoError(t, err)
		assert.Equal(t, []byte(issuerB.ID), auth.Signer)

		require.NoError(t, endorseSetup(t, endorserTMS(t), chain, domain, setupRequest(t, tmsID, newRaw, auth)))
	})

	t.Run("a node holding no issuer key cannot authorize", func(t *testing.T) {
		auth, err := authorize(t, signerTMS(t, tmsID, currentPP, outsider))
		require.Error(t, err)
		assert.Nil(t, auth)
		assert.Contains(t, err.Error(), "holds no key of any current issuer")
	})

	t.Run("a node whose TMS does not exist cannot authorize", func(t *testing.T) {
		tmsp := &tokenmock.FakeTokenManagerServiceProvider{}
		tmsp.GetTokenManagerServiceReturns(nil, errors.New("no such tms"))
		provider := token2.NewManagementServiceProvider(nil, tmsp, identityNormalizer{}, &tokenmock.VaultProvider{}, nil, nil)

		_, err := authorize(t, provider)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "no tms found")
	})

	t.Run("a driver with no TMS provider cannot authorize", func(t *testing.T) {
		auth, err := authorize(t, nil)
		require.Error(t, err)
		assert.Nil(t, auth)
		assert.Contains(t, err.Error(), "no token management service provider")
	})

	t.Run("a TMS with no public parameters cannot authorize", func(t *testing.T) {
		ppm := &drivermock.PublicParamsManager{}
		ppm.PublicParametersReturns(nil)
		tms := &drivermock.TokenManagerService{}
		tms.PublicParamsManagerReturns(ppm)
		tmsp := &tokenmock.FakeTokenManagerServiceProvider{}
		tmsp.GetTokenManagerServiceReturns(tms, nil)
		vaults := &tokenmock.VaultProvider{}
		vaults.VaultReturns(&drivermock.Vault{}, nil)
		provider := token2.NewManagementServiceProvider(nil, tmsp, identityNormalizer{}, vaults, nil, nil)

		auth, err := authorize(t, provider)
		require.Error(t, err)
		assert.Nil(t, auth)
		assert.Contains(t, err.Error(), "no current public parameters")
	})

	t.Run("an authorization is bound to the exact new parameters", func(t *testing.T) {
		auth, err := authorize(t, signerTMS(t, tmsID, currentPP, issuerA))
		require.NoError(t, err)

		// The same signature, presented for other parameters, is refused.
		_, otherRaw := zkParams(t, issuerA, outsider)
		err = endorseSetup(t, endorserTMS(t), chain, domain, setupRequest(t, tmsID, otherRaw, auth))
		require.ErrorIs(t, err, endorsement.ErrSetupUnauthorized)
	})

	t.Run("an authorization is bound to the chain version", func(t *testing.T) {
		auth, err := authorize(t, signerTMS(t, tmsID, currentPP, issuerA))
		require.NoError(t, err)

		moved := chainState{raw: currentRaw, version: version + 1}
		err = endorseSetup(t, endorserTMS(t), moved, domain, setupRequest(t, tmsID, newRaw, auth))
		require.ErrorIs(t, err, endorsement.ErrSetupUnauthorized)
	})

	t.Run("an authorization is bound to the TokenState", func(t *testing.T) {
		auth, err := authorize(t, signerTMS(t, tmsID, currentPP, issuerA))
		require.NoError(t, err)

		other := eip712.Domain{ChainID: domain.ChainID, VerifyingContract: addrOf(0x98)}
		err = endorseSetup(t, endorserTMS(t), chain, other, setupRequest(t, tmsID, newRaw, auth))
		require.ErrorIs(t, err, endorsement.ErrSetupUnauthorized)
	})

	t.Run("a TMS that has not caught up with the chain is refused, not trusted", func(t *testing.T) {
		// The chain rotated issuerA out; this node still runs the old parameters and holds issuerA's key.
		// It signs with the identity it knows, and the endorsers, who read the chain, refuse it.
		_, chainRaw := zkParams(t, issuerB)
		auth, err := authorize(t, signerTMS(t, tmsID, currentPP, issuerA))
		require.NoError(t, err)

		err = endorseSetup(t, endorserTMS(t), chainState{raw: chainRaw, version: version}, domain, setupRequest(t, tmsID, newRaw, auth))
		require.ErrorIs(t, err, endorsement.ErrSetupUnauthorized)
		assert.Contains(t, err.Error(), "not a current issuer")
	})

	t.Run("a key that is held but is not the claimed issuer's is refused", func(t *testing.T) {
		// A signature by outsider's key claiming to be issuerA does not verify under issuerA's identity.
		sig, err := outsider.Signer.Sign(msg)
		require.NoError(t, err)
		auth := &endorsement.SetupAuthorization{Signer: issuerA.ID, Signature: sig}

		err = endorseSetup(t, endorserTMS(t), chain, domain, setupRequest(t, tmsID, newRaw, auth))
		require.ErrorIs(t, err, endorsement.ErrSetupUnauthorized)
	})
}

// TestSetupPublicParamsThroughTheDriverAuthorizer is the whole sender side: network.SetupPublicParams
// asks the driver's authorizer, and the request it hands the endorsers is accepted by the real endorser
// logic. No stand-in signs or verifies.
func TestSetupPublicParamsThroughTheDriverAuthorizer(t *testing.T) {
	issuer, outsider := newIssuerKey(t), newIssuerKey(t)
	currentPP, currentRaw := zkParams(t, issuer)
	_, newRaw := zkParams(t, issuer, outsider)

	h := newSetupHarness(t, currentRaw)
	d := &evmDriver{tmsProvider: signerTMS(t, h.tmsID, currentPP, issuer)}
	h.n.SetSetupAuthorizer(d.authorizeSetupWithLocalIssuer)

	_, err := h.n.SetupPublicParams(viewCtx(t), h.tmsID, newRaw, nil, driverTxID())
	require.NoError(t, err)
	req := h.endorser.seen
	require.NotNil(t, req)
	require.NotNil(t, req.SetupAuthorization)

	binding, err := h.n.binding(testNamespace)
	require.NoError(t, err)
	domain := eip712.Domain{ChainID: bigInt(testChainID), VerifyingContract: binding.tokenState}
	ms, err := d.tmsProvider.GetManagementService(token2.WithTMSID(h.tmsID))
	require.NoError(t, err)
	require.NoError(t, endorseSetup(t, ms, chainState{raw: currentRaw, version: harnessVersion}, domain, req),
		"the endorser accepts the request that SetupPublicParams built")

	t.Run("a node without an issuer key sends no request", func(t *testing.T) {
		h := newSetupHarness(t, currentRaw)
		d := &evmDriver{tmsProvider: signerTMS(t, h.tmsID, currentPP, outsider)}
		h.n.SetSetupAuthorizer(d.authorizeSetupWithLocalIssuer)

		_, err := h.n.SetupPublicParams(viewCtx(t), h.tmsID, newRaw, nil, driverTxID())
		require.Error(t, err)
		assert.Nil(t, h.endorser.seen, "no endorser is asked")
	})
}

func addrOf(low byte) client.Address {
	var a client.Address
	a[len(a)-1] = low

	return a
}

// TestEndorserVerifiesThroughTheTMSSignatureService is the endorser side as esp.go wires it: a real
// Responder from ServiceFactory.NewResponder resolves the node's real TMS and verifies the issuer's
// signature through its SignatureService. This is the success path of the verifier closure in esp.go.
func TestEndorserVerifiesThroughTheTMSSignatureService(t *testing.T) {
	tmsID := token2.TMSID{Network: "evm-net", Namespace: "token"}
	issuer, outsider := newIssuerKey(t), newIssuerKey(t)
	currentPP, currentRaw := zkParams(t, issuer)
	_, newRaw := zkParams(t, issuer, outsider)
	const version = uint64(7)

	tokenState := addrOf(0x99)
	domain := eip712.Domain{ChainID: bigInt(testChainID), VerifyingContract: tokenState}
	endorserSigner, err := eip712.NewSignerFromBytes(append(make([]byte, 31), 1))
	require.NoError(t, err)
	registry, err := endorsement.NewRegistry([]endorsement.Endorser{{Identity: view.Identity("endorser-1"), Address: endorserSigner.Address()}})
	require.NoError(t, err)
	auth, err := endorsement.NewAuthorizer([]view.Identity{view.Identity("requester")})
	require.NoError(t, err)

	evmClient := &mock.EVMClient{}
	evmClient.CallReturns(make([]byte, 32), nil) // graphHiding() -> false (nogh)
	factory, err := endorsement.NewServiceFactory(endorsement.FactoryConfig{
		Client: evmClient, ViewManager: fakeViewManager{}, PPValidator: zkdriver.PublicParametersDeserializer{},
	})
	require.NoError(t, err)
	require.NoError(t, factory.Register(tmsID, endorsement.TMSConfig{
		Registry: registry, Threshold: 1, Domain: domain, TokenState: tokenState,
		PublicParams: chainState{raw: currentRaw, version: version}, Authorizer: auth, SetupAuthorizer: auth,
	}))

	// The node that verifies runs the real TMS; the node that signs runs its own.
	endorserTMS, err := signerTMS(t, tmsID, currentPP).GetManagementService(token2.WithTMSID(tmsID))
	require.NoError(t, err)
	responder, err := factory.NewResponder(endorserSigner, func(id token2.TMSID) (*token2.ManagementService, error) {
		require.Equal(t, tmsID, id)

		return endorserTMS, nil
	})
	require.NoError(t, err)

	d := &evmDriver{tmsProvider: signerTMS(t, tmsID, currentPP, issuer)}
	authorization, err := d.authorizeSetupWithLocalIssuer(viewCtx(t), tmsID, endorsement.SetupAuthorizationMessage(domain, version, currentRaw, newRaw))
	require.NoError(t, err)
	request := func(raw []byte, a *endorsement.SetupAuthorization) *endorsement.EndorseRequest {
		return setupRequest(t, tmsID, raw, a)
	}

	t.Run("an issuer's authorization is endorsed", func(t *testing.T) {
		resp := responder.Handle(t.Context(), view.Identity("requester"), request(newRaw, authorization))
		require.NoError(t, resp.Error())
		assert.NotEmpty(t, resp.Signature)
	})

	t.Run("a request with no authorization is refused", func(t *testing.T) {
		resp := responder.Handle(t.Context(), view.Identity("requester"), request(newRaw, nil))
		require.Error(t, resp.Error())
		assert.Empty(t, resp.Signature)
		assert.Contains(t, resp.Err, endorsement.ErrSetupUnauthorized.Error())
	})

	t.Run("a requester that is not on the allowlist is refused even with a valid authorization", func(t *testing.T) {
		resp := responder.Handle(t.Context(), view.Identity("stranger"), request(newRaw, authorization))
		require.Error(t, resp.Error())
		assert.Empty(t, resp.Signature)
	})

	t.Run("an outsider's own key is refused", func(t *testing.T) {
		sig, err := outsider.Signer.Sign(endorsement.SetupAuthorizationMessage(domain, version, currentRaw, newRaw))
		require.NoError(t, err)
		resp := responder.Handle(t.Context(), view.Identity("requester"),
			request(newRaw, &endorsement.SetupAuthorization{Signer: outsider.ID, Signature: sig}))
		require.Error(t, resp.Error())
		assert.Empty(t, resp.Signature)
		assert.Contains(t, resp.Err, endorsement.ErrSetupUnauthorized.Error())
	})
}

// TestInstallEndorsementInstallsTheSetupAuthorizer: a network built by the driver can authorize a
// re-setup. Without the authorizer every rotation would be refused before reaching an endorser.
func TestInstallEndorsementInstallsTheSetupAuthorizer(t *testing.T) {
	tmsID := token2.TMSID{Network: "evm-net", Namespace: "tms-a"}
	for name, cfg := range map[string]*Config{"an endorser node": endorserConfig(t), "a plain node": validConfig()} {
		t.Run(name, func(t *testing.T) {
			cfg.Contracts.TokenState = "0x" + repeat("aa", 20)
			cfg.Endorsement.Allowlist = []string{"alice"}
			cfg.applyDefaults()
			require.NoError(t, cfg.Validate())
			d := &evmDriver{
				resolver: &crossTMSResolver{
					network: "evm-net",
					order:   []token2.TMSID{tmsID},
					configs: map[token2.TMSID]*Config{tmsID: cfg},
				},
				identities:   fakeIdentityProvider{},
				viewManager:  fakeViewManager{},
				ppValidator:  fakePPValidator{},
				viewRegistry: &capturingRegistry{},
			}
			n, err := driverNewWithClient(d, "evm-net", "", &mock.EVMClient{})
			require.NoError(t, err)
			assert.NotNil(t, n.setupAuthorizer, "the driver installs the authorizer")
		})
	}
}
