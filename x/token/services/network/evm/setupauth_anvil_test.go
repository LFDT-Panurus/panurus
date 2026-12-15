/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package evm

// Regression test for GHSA-prr5-fq6p-qq7x on a real EVM node (anvil). An allowlisted node that is not
// an issuer must not be able to replace the public parameters of a zkatdlog TMS through three honest
// endorsers (2-of-3), while a current issuer still can. The contracts are deployed by the project's
// Deploy.s.sol; endorsers are the real Responder (wired as esp.go wires it) reading the chain through
// pp.ChainProvider and the getToken ledger, with the zkatdlog validator and issuer deserializer built
// from the parameters on chain; requests travel from the real endorsement.Service and Initiator over
// in-memory sessions; every transaction goes through network.Broadcast and the driver's submitter.

import (
	"context"
	"encoding/hex"
	"fmt"
	"math/big"
	"os"
	"testing"
	"time"

	math "github.com/IBM/mathlib"
	"github.com/decred/dcrd/dcrec/secp256k1/v4"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"
	"github.com/hyperledger-labs/fabric-smart-client/platform/view/view"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/trace"

	token2 "github.com/LFDT-Panurus/panurus/token"
	zkdriver "github.com/LFDT-Panurus/panurus/token/core/zkatdlog/nogh/v1/driver"
	"github.com/LFDT-Panurus/panurus/token/core/zkatdlog/nogh/v1/issue"
	"github.com/LFDT-Panurus/panurus/token/core/zkatdlog/nogh/v1/setup"
	tdriver "github.com/LFDT-Panurus/panurus/token/driver"
	"github.com/LFDT-Panurus/panurus/token/driver/protos-go/v1/request"
	"github.com/LFDT-Panurus/panurus/token/services/network/driver"
	"github.com/LFDT-Panurus/panurus/token/services/utils"
	"github.com/LFDT-Panurus/panurus/token/token"
	"github.com/LFDT-Panurus/panurus/x/token/services/network/evm/client"
	"github.com/LFDT-Panurus/panurus/x/token/services/network/evm/crypto"
	"github.com/LFDT-Panurus/panurus/x/token/services/network/evm/eip712"
	"github.com/LFDT-Panurus/panurus/x/token/services/network/evm/endorsement"
	"github.com/LFDT-Panurus/panurus/x/token/services/network/evm/pp"
)

// --- in-memory FSC sessions (as endorsement/fakes_test.go) ----------------------------------------

type saSession struct {
	caller        view.Identity
	inbox, peerBx chan *view.Message
}

func (s *saSession) Info() view.SessionInfo { return view.SessionInfo{ID: "sa", Caller: s.caller} }
func (s *saSession) Send(_ context.Context, p []byte) error {
	s.peerBx <- &view.Message{Status: view.OK, Payload: p}

	return nil
}

func (s *saSession) SendError(_ context.Context, p []byte) error {
	s.peerBx <- &view.Message{Status: view.ERROR, Payload: p}

	return nil
}
func (s *saSession) Receive() <-chan *view.Message { return s.inbox }
func (s *saSession) Close()                        {}

type saViewCtx struct {
	ctx        context.Context //nolint:containedctx
	me         view.Identity
	own        view.Session
	responders map[string]*endorsement.Responder
}

func (c *saViewCtx) Context() context.Context { return c.ctx }
func (c *saViewCtx) ID() string               { return "sa" }
func (c *saViewCtx) Me() view.Identity        { return c.me }
func (c *saViewCtx) Session() view.Session    { return c.own }

// GetSession opens a session from this node (the authenticated caller) to an endorser and runs that
// endorser's Responder.Call on the other end.
func (c *saViewCtx) GetSession(_ view.View, party view.Identity, _ ...view.View) (view.Session, error) {
	a, b := make(chan *view.Message, 4), make(chan *view.Message, 4)
	initEnd := &saSession{caller: party, inbox: a, peerBx: b}
	endEnd := &saSession{caller: c.me, inbox: b, peerBx: a}
	r := c.responders[party.UniqueID()]
	go func() { _, _ = r.Call(&saViewCtx{ctx: context.Background(), me: party, own: endEnd}) }()

	return initEnd, nil
}

func (c *saViewCtx) StartSpanFrom(ctx context.Context, _ string, _ ...trace.SpanStartOption) (context.Context, trace.Span) {
	return ctx, trace.SpanFromContext(ctx)
}
func (c *saViewCtx) GetService(any) (any, error) { return nil, errors.New("no services") }
func (c *saViewCtx) RunView(view.View, ...view.RunViewOption) (any, error) {
	panic("not used")
}
func (c *saViewCtx) IsMe(view.Identity) bool { return false }
func (c *saViewCtx) Initiator() view.View    { return nil }
func (c *saViewCtx) GetSessionByID(string, view.Identity) (view.Session, error) {
	panic("not used")
}
func (c *saViewCtx) OnError(func()) {}

// saViewManager is a node's view manager: it runs the Initiator as that node.
type saViewManager struct{ ctx *saViewCtx }

func (m saViewManager) InitiateView(_ context.Context, v view.View) (any, error) {
	return v.Call(m.ctx)
}

// --- zkatdlog issue requests ----------------------------------------------------------------------

func saAnvilIssue(t *testing.T, pp *setup.PublicParams, issuer, auditor *testSigner, owner tdriver.Identity,
	value uint64, anchor string, inputs []*issue.ActionInput,
) []byte {
	t.Helper()
	iss := issue.NewIssuer("USD", issuer, pp)
	action, _, err := iss.GenerateZKIssue([]uint64{value}, [][]byte{owner})
	require.NoError(t, err)
	action.Inputs = inputs
	raw, err := action.Serialize()
	require.NoError(t, err)
	tr := &tdriver.TokenRequest{Actions: []*tdriver.TypedAction{{Type: request.ActionType_ACTION_TYPE_ISSUE, Raw: raw}}}
	msg, err := tr.MarshalToMessageToSign([]byte(anchor))
	require.NoError(t, err)
	asig, err := auditor.Sign(msg)
	require.NoError(t, err)
	isig, err := iss.SignTokenActions(msg)
	require.NoError(t, err)
	tr.Signatures = append(tr.Signatures,
		&tdriver.RequestSignature{Auditor: &tdriver.AuditorSignature{Identity: auditor.ID, Signature: asig}},
		&tdriver.RequestSignature{Action: &tdriver.ActionSignature{ActionID: 0, Signature: isig}})
	b, err := tr.Bytes()
	require.NoError(t, err)

	return b
}

type saLocalPP struct{ raw []byte }

func (p saLocalPP) PublicParamsHash() token2.PPHash { return crypto.SHA256(p.raw) }

func TestSetupAuthorizationAgainstAnvil(t *testing.T) {
	endpoint := startAnvil(t)
	ctx := t.Context()

	mk := func() *testSigner {
		s, err := newECDSASigner()
		require.NoError(t, err)

		return s
	}
	honestIssuer, honestAuditor, bob := mk(), mk(), mk()
	aliceIssuerKey, aliceAuditorKey, aliceOwner := mk(), mk(), mk()

	ipk, err := os.ReadFile("../../../../../token/core/zkatdlog/nogh/v1/testdata/bn254/idemix/msp/IssuerPublicKey")
	require.NoError(t, err)
	genuine, err := setup.Setup(32, ipk, math.BN254)
	require.NoError(t, err)
	genuine.SetIssuers([]tdriver.Identity{honestIssuer.ID})
	require.NoError(t, genuine.SetAuditors([]tdriver.Identity{honestAuditor.ID}))
	pp0, err := genuine.Serialize()
	require.NoError(t, err)

	// Three endorsers, threshold 2, deployed with the genuine parameters by the project's deploy script.
	signers, addrs, bindings := []*eip712.Signer{}, []client.Address{}, []EndorserBinding{}
	for k := byte(1); k <= 3; k++ {
		key := make([]byte, 32)
		key[31] = k
		s, err := eip712.NewSignerFromBytes(key)
		require.NoError(t, err)
		signers = append(signers, s)
		addrs = append(addrs, s.Address())
		bindings = append(bindings, EndorserBinding{Address: s.Address().Hex(), FSCIdentity: fmt.Sprintf("endorser-%d", k)})
	}
	tokenState := deployContractsWithQuorum(t, endpoint, addrs, 2, pp0)
	evmClient, err := client.NewJSONRPCClient(endpoint, nil)
	require.NoError(t, err)

	cfg := validConfig()
	cfg.Endpoint = endpoint
	cfg.Contracts.TokenState = tokenState.Hex()
	cfg.Endorsement.Threshold = 2
	cfg.Endorsement.Endorsers = bindings
	cfg.Finality.BlockTag = client.BlockTagLatest
	cfg.Finality.PollInterval = 50 * time.Millisecond
	cfg.Finality.Timeout = 15 * time.Second
	cfg.applyDefaults()
	require.NoError(t, cfg.Validate())
	keyBytes, err := hex.DecodeString(anvilKey1)
	require.NoError(t, err)
	submitter, err := NewSubmitter(evmClient, secp256k1.PrivKeyFromBytes(keyBytes), tokenState, big.NewInt(testChainID), cfg.Gas)
	require.NoError(t, err)
	n, err := newNetwork("evm-net", evmClient, []namespaceConfig{{Namespace: "token", Config: cfg, Submitter: submitter}}, nil, nil)
	require.NoError(t, err)
	_, err = n.Connect("token")
	require.NoError(t, err)
	domain := eip712.Domain{ChainID: big.NewInt(testChainID), VerifyingContract: tokenState}
	tmsID := token2.TMSID{Network: "evm-net", Namespace: "token"}

	// Honest endorsers, wired as esp.go's NewResponder: the allowlist names every requesting node.
	chainPP := pp.NewChainProvider(evmClient, tokenState, client.BlockTagLatest)
	auth, err := endorsement.NewAuthorizer([]view.Identity{view.Identity("issuer"), view.Identity("alice"), view.Identity("bob")})
	require.NoError(t, err)
	entries, responders := []endorsement.Endorser{}, map[string]*endorsement.Responder{}
	for i, s := range signers {
		id := view.Identity(bindings[i].FSCIdentity)
		entries = append(entries, endorsement.Endorser{Identity: id, Address: s.Address()})
		responders[id.UniqueID()] = endorsement.NewResponder(
			func(token2.TMSID) (*endorsement.Authorizer, error) { return auth, nil },
			func(token2.TMSID) (*endorsement.Authorizer, error) { return auth, nil },
			func(token2.TMSID) (*endorsement.DeltaFactory, error) {
				// The TMS this node runs: built from the parameters on chain (pp.Watcher reloads it).
				raw, _, err := chainPP.PublicParams(ctx)
				if err != nil {
					return nil, err
				}
				ppv, err := zkdriver.PublicParametersDeserializer{}.PublicParametersFromBytes(raw)
				if err != nil {
					return nil, err
				}
				dv, err := zkdriver.ValidatorDriver{}.NewValidator(ppv, utils.DefaultResourceLimits())
				if err != nil {
					return nil, err
				}

				return endorsement.NewDeltaFactory(token2.NewValidator(dv), saLocalPP{raw}, chainPP, evmClient, tokenState, client.BlockTagLatest), nil
			},
			func(token2.TMSID) (*endorsement.SetupDeltaFactory, error) {
				return endorsement.NewSetupDeltaFactory(zkdriver.PublicParametersDeserializer{}, chainPP, domain, func() (endorsement.IssuerVerifierProvider, error) {
					// What the TMS's signature service is built on: the zkatdlog deserializer of the
					// parameters currently on chain.
					raw, _, err := chainPP.PublicParams(ctx)
					if err != nil {
						return nil, err
					}
					ppv, err := zkdriver.PublicParametersDeserializer{}.PublicParametersFromBytes(raw)
					if err != nil {
						return nil, err
					}
					d, err := zkdriver.NewDeserializer(ppv.(*setup.PublicParams))
					if err != nil {
						return nil, err
					}

					return saIssuerVerifiers{d}, nil
				}), nil
			},
			s,
			func(token2.TMSID) (eip712.Domain, error) { return domain, nil },
		)
	}
	reg, err := endorsement.NewRegistry(entries)
	require.NoError(t, err)
	node := func(name string) (*endorsement.Service, *saViewCtx) {
		vctx := &saViewCtx{ctx: ctx, me: view.Identity(name), responders: responders}
		svc, err := endorsement.NewService(reg, 2, domain, saViewManager{vctx})
		require.NoError(t, err)

		return svc, vctx
	}
	broadcast := func(step string, env *envelope) {
		require.NoError(t, n.Broadcast(ctx, env), step)
		require.Equal(t, uint64(1), waitMined(t, evmClient, env.EthTxHash), step+" reverted")
		t.Logf("%s: mined %s", step, env.EthTxHash)
	}
	approve := func(caller, anchor string, req []byte) (*envelope, error) {
		svc, vctx := node(caller)
		res, err := svc.Endorse(vctx, &endorsement.EndorseRequest{Kind: endorsement.KindApproval, TokenRequest: req, TMSID: tmsID, Anchor: anchor})
		if err != nil {
			return nil, err
		}

		return newApprovedEnvelope(anchor, "token", res.Delta, res.Endorsements), nil
	}
	query := func(id *token.ID) ([]byte, bool) {
		data, err := n.QueryTokens(ctx, "token", []*token.ID{id})
		require.NoError(t, err)
		spent, err := n.AreTokensSpent(ctx, "token", []*token.ID{id}, nil)
		require.NoError(t, err)

		return data[0], spent[0]
	}

	chainState := func() ([]byte, uint64) {
		raw, version, err := chainPP.PublicParams(ctx)
		require.NoError(t, err)

		return raw, version
	}
	// authorizerOf signs the authorization with key, claiming to be claimed.
	authorizerOf := func(key *testSigner, claimed tdriver.Identity) setupAuthorizer {
		return func(_ view.Context, _ token2.TMSID, msg []byte) (*endorsement.SetupAuthorization, error) {
			sig, err := key.Signer.Sign(msg)
			if err != nil {
				return nil, err
			}

			return &endorsement.SetupAuthorization{Signer: claimed, Signature: sig}, nil
		}
	}

	// Step 0: the honest issuer issues 500 USD to bob.
	anchorV := n.ComputeTxID(&driver.TxID{Creator: []byte("issuer")})
	envV, err := approve("issuer", anchorV, saAnvilIssue(t, genuine, honestIssuer, honestAuditor, bob.ID, 500, anchorV, nil))
	require.NoError(t, err)
	broadcast("step 0 honest issue to bob", envV)
	bobID := &token.ID{TxId: anchorV, Index: 0}
	bobData, _ := query(bobID)
	require.NotEmpty(t, bobData)

	// alice's issue request, signed with her own issuer and auditor keys.
	anchorA := n.ComputeTxID(&driver.TxID{Creator: []byte("alice")})
	reqA := saAnvilIssue(t, genuine, aliceIssuerKey, aliceAuditorKey, aliceOwner.ID, 1_000_000, anchorA, nil)
	_, err = approve("alice", anchorA, reqA)
	require.Error(t, err, "control: alice's issue must be refused under the genuine parameters")

	// The parameters alice wants: her own issuer and auditor added to the genuine ones.
	rotAny, err := zkdriver.PublicParametersDeserializer{}.PublicParametersFromBytes(pp0)
	require.NoError(t, err)
	rot := rotAny.(*setup.PublicParams)
	rot.AddIssuer(aliceIssuerKey.ID)
	rot.AddAuditor(aliceAuditorKey.ID)
	rotRaw, err := rot.Serialize()
	require.NoError(t, err)
	aliceSvc, aliceCtx := node("alice")
	n.SetEndorsementFactoryByID(func(token2.TMSID) (endorsementService, error) { return aliceSvc, nil })

	unchanged := func(step string) {
		raw, version := chainState()
		require.Equal(t, pp0, raw, step+": the parameters must be untouched")
		require.Equal(t, uint64(0), version, step+": the version must be untouched")
	}

	// The attack of the advisory, in every form a non-issuer can take. None may produce an endorsement.
	t.Run("a non-issuer cannot rotate the parameters", func(t *testing.T) {
		t.Run("through the driver, authorizing with its own key", func(t *testing.T) {
			n.SetSetupAuthorizer(authorizerOf(aliceIssuerKey, aliceIssuerKey.ID))
			_, err := n.SetupPublicParams(aliceCtx, tmsID, rotRaw, view.Identity("alice"), driver.TxID{Creator: []byte("alice")})
			require.Error(t, err)
			require.ErrorContains(t, err, endorsement.ErrSetupUnauthorized.Error())
			unchanged("own key")
		})
		t.Run("through the driver, claiming the issuer's identity", func(t *testing.T) {
			n.SetSetupAuthorizer(authorizerOf(aliceIssuerKey, honestIssuer.ID))
			_, err := n.SetupPublicParams(aliceCtx, tmsID, rotRaw, view.Identity("alice"), driver.TxID{Creator: []byte("alice")})
			require.Error(t, err)
			require.ErrorContains(t, err, endorsement.ErrSetupUnauthorized.Error())
			unchanged("claimed identity")
		})
		t.Run("through the driver, with no way to authorize", func(t *testing.T) {
			n.SetSetupAuthorizer(nil)
			_, err := n.SetupPublicParams(aliceCtx, tmsID, rotRaw, view.Identity("alice"), driver.TxID{Creator: []byte("alice")})
			require.Error(t, err)
			unchanged("no authorizer")
		})
		t.Run("straight to the endorsers, as the PoC did, with no authorization", func(t *testing.T) {
			_, err := aliceSvc.Endorse(aliceCtx, &endorsement.EndorseRequest{
				Kind: endorsement.KindSetup, PublicParamsRaw: rotRaw, TMSID: tmsID,
				Anchor: n.ComputeTxID(&driver.TxID{Creator: []byte("alice")}),
			})
			require.Error(t, err)
			require.ErrorContains(t, err, endorsement.ErrSetupUnauthorized.Error())
			unchanged("no authorization")
		})
	})

	// Without the rotation, nothing alice wants works.
	_, err = approve("alice", anchorA, reqA)
	require.Error(t, err, "alice still cannot issue")
	// The burn of the advisory: an issue whose input is bob's token, which bob does not sign.
	anchorB := n.ComputeTxID(&driver.TxID{Creator: []byte("alice-burn")})
	reqB := saAnvilIssue(t, genuine, aliceIssuerKey, aliceAuditorKey, aliceOwner.ID, 1, anchorB,
		[]*issue.ActionInput{{ID: *bobID, Token: bobData}})
	_, err = approve("alice", anchorB, reqB)
	require.Error(t, err, "alice cannot consume bob's token")
	data, spent := query(bobID)
	require.Equal(t, bobData, data, "bob's token is intact")
	require.False(t, spent)

	// The honest path: a current issuer authorizes the same kind of rotation, and it goes through.
	n.SetSetupAuthorizer(authorizerOf(honestIssuer, honestIssuer.ID))
	issuerSvc, issuerCtx := node("issuer")
	n.SetEndorsementFactoryByID(func(token2.TMSID) (endorsementService, error) { return issuerSvc, nil })
	envR, err := n.SetupPublicParams(issuerCtx, tmsID, rotRaw, view.Identity("issuer"), driver.TxID{Creator: []byte("issuer")})
	require.NoError(t, err, "the honest issuer's rotation must be endorsed")
	broadcast("an issuer-authorized rotation", envR.(*envelope))
	raw, version := chainState()
	require.Equal(t, rotRaw, raw)
	require.Equal(t, uint64(1), version)

	// The authorization of that rotation cannot be replayed once the chain has moved on. The first
	// authorization, over pp0 -> rotRaw, is kept; the issuer then makes a second, legitimate update.
	replay, err := honestIssuer.Signer.Sign(endorsement.SetupAuthorizationMessage(domain, 0, pp0, rotRaw))
	require.NoError(t, err)
	secondAny, err := zkdriver.PublicParametersDeserializer{}.PublicParametersFromBytes(rotRaw)
	require.NoError(t, err)
	second := secondAny.(*setup.PublicParams)
	second.AddAuditor(aliceOwner.ID)
	secondRaw, err := second.Serialize()
	require.NoError(t, err)
	envS, err := n.SetupPublicParams(issuerCtx, tmsID, secondRaw, view.Identity("issuer"), driver.TxID{Creator: []byte("issuer")})
	require.NoError(t, err)
	broadcast("a second issuer-authorized update", envS.(*envelope))

	t.Run("an authorization cannot be replayed", func(t *testing.T) {
		// A node that is not an issuer tries to put rotRaw back, with the issuer's old authorization.
		_, err := aliceSvc.Endorse(aliceCtx, &endorsement.EndorseRequest{
			Kind: endorsement.KindSetup, PublicParamsRaw: rotRaw, TMSID: tmsID,
			Anchor:             n.ComputeTxID(&driver.TxID{Creator: []byte("alice")}),
			SetupAuthorization: &endorsement.SetupAuthorization{Signer: honestIssuer.ID, Signature: replay},
		})
		require.Error(t, err)
		require.ErrorContains(t, err, endorsement.ErrSetupUnauthorized.Error())
		got, v := chainState()
		require.Equal(t, secondRaw, got)
		require.Equal(t, uint64(2), v)
	})

	t.Run("the current parameters cannot be resubmitted", func(t *testing.T) {
		// Even authorized: it would only bump the version and revert every in-flight delta.
		sig, err := honestIssuer.Signer.Sign(endorsement.SetupAuthorizationMessage(domain, 2, secondRaw, secondRaw))
		require.NoError(t, err)
		_, err = issuerSvc.Endorse(issuerCtx, &endorsement.EndorseRequest{
			Kind: endorsement.KindSetup, PublicParamsRaw: secondRaw, TMSID: tmsID,
			Anchor:             n.ComputeTxID(&driver.TxID{Creator: []byte("issuer")}),
			SetupAuthorization: &endorsement.SetupAuthorization{Signer: honestIssuer.ID, Signature: sig},
		})
		require.Error(t, err)
		_, v := chainState()
		require.Equal(t, uint64(2), v)
	})

	// The rotation the issuer chose took effect: alice, now a listed issuer by the issuer's decision, can issue.
	envA, err := approve("alice", anchorA, reqA)
	require.NoError(t, err, "after the issuer's rotation alice's issue is endorsed")
	broadcast("issue under the rotated parameters", envA)
}

// saIssuerVerifiers adapts the zkatdlog deserializer to what a TMS's signature service provides.
type saIssuerVerifiers struct{ d *zkdriver.Deserializer }

func (a saIssuerVerifiers) IssuerVerifier(ctx context.Context, id token2.Identity) (token2.Verifier, error) {
	return a.d.GetIssuerVerifier(ctx, id)
}
