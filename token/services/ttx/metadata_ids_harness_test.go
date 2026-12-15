/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package ttx_test

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	mathlib "github.com/IBM/mathlib"
	drivermock "github.com/LFDT-Panurus/panurus/internal/mock"
	"github.com/LFDT-Panurus/panurus/internal/token/services/ttx/dep"
	"github.com/LFDT-Panurus/panurus/token"
	"github.com/LFDT-Panurus/panurus/token/core/common"
	fabv1 "github.com/LFDT-Panurus/panurus/token/core/fabtoken/v1"
	"github.com/LFDT-Panurus/panurus/token/core/fabtoken/v1/actions"
	fabdriver "github.com/LFDT-Panurus/panurus/token/core/fabtoken/v1/driver"
	"github.com/LFDT-Panurus/panurus/token/core/fabtoken/v1/setup"
	fabvalidator "github.com/LFDT-Panurus/panurus/token/core/fabtoken/v1/validator"
	ppproto "github.com/LFDT-Panurus/panurus/token/core/zkatdlog/nogh/protos-go/v1/pp"
	zkv1 "github.com/LFDT-Panurus/panurus/token/core/zkatdlog/nogh/v1"
	zkdriver "github.com/LFDT-Panurus/panurus/token/core/zkatdlog/nogh/v1/driver"
	zksetup "github.com/LFDT-Panurus/panurus/token/core/zkatdlog/nogh/v1/setup"
	zktoken "github.com/LFDT-Panurus/panurus/token/core/zkatdlog/nogh/v1/token"
	zkvalidator "github.com/LFDT-Panurus/panurus/token/core/zkatdlog/nogh/v1/validator"
	"github.com/LFDT-Panurus/panurus/token/driver"
	"github.com/LFDT-Panurus/panurus/token/driver/protos-go/v1/request"
	tokenmock "github.com/LFDT-Panurus/panurus/token/mock"
	"github.com/LFDT-Panurus/panurus/token/services/identity"
	x509id "github.com/LFDT-Panurus/panurus/token/services/identity/x509"
	"github.com/LFDT-Panurus/panurus/token/services/logging"
	"github.com/LFDT-Panurus/panurus/token/services/network"
	"github.com/LFDT-Panurus/panurus/token/services/network/common/rws/keys"
	"github.com/LFDT-Panurus/panurus/token/services/network/common/rws/translator"
	"github.com/LFDT-Panurus/panurus/token/services/storage/db/kvs"
	"github.com/LFDT-Panurus/panurus/token/services/utils"
	token2 "github.com/LFDT-Panurus/panurus/token/token"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/trace/noop"
)

// ---------------------------------------------------------------------------------------------
// Shared harness for the PoC tests in this package (poc_*_test.go).
//
// Real code: x509 identities with real keys loaded through the production x509 KeyManager, the
// fabtoken and zkatdlog/nogh/v1 drivers (TransferService, IssueService, TokensService,
// deserializers; zkatdlog with real Pedersen commitments and ZK proofs over BN254 public
// parameters built with the repository's idemix test issuer key), common.NewStandardAuthorization,
// both ledger validators (VerifyTokenRequestFromRaw with real signature verification), and the
// Fabric RWSet translator over an in-memory ledger namespace.
// Mocks: wallet-service lookups, identity-provider signer lookups, vault/query engine.
// ---------------------------------------------------------------------------------------------

const fxNS = "pocns"

// fxParty is an x509 owner identity with a real signing key, loaded through the production
// x509 KeyManager from an MSP folder.
type fxParty struct {
	name      string
	id        token.Identity // typed (x509) owner identity, as it appears on tokens
	auditInfo []byte
	signer    driver.Signer
}

func newFxParty(t *testing.T, name string) *fxParty {
	t.Helper()
	dir := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "signcerts"), 0o700))
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "keystore"), 0o700))
	sk, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(time.Now().UnixNano()),
		Subject:      pkix.Name{CommonName: name, OrganizationalUnit: []string{"client"}},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(24 * time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &sk.PublicKey, sk)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "signcerts", "cert.pem"), pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o600))
	pkcs8, err := x509.MarshalPKCS8PrivateKey(sk)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "keystore", "priv_sk"), pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: pkcs8}), 0o600))

	km, _, err := x509id.NewKeyManager(dir, nil, x509id.NewKeyStore(kvs.NewTrackedMemory()))
	require.NoError(t, err)
	desc, err := km.Identity(t.Context(), nil)
	require.NoError(t, err)
	require.NotNil(t, desc.Signer, "x509 key manager must load the signing key")
	typed, err := identity.WrapWithType(x509id.IdentityType, desc.Identity)
	require.NoError(t, err)

	return &fxParty{name: name, id: typed, auditInfo: desc.AuditInfo, signer: desc.Signer}
}

// countingSigner records every message the wrapped (real) signer signs.
type countingSigner struct {
	driver.Signer
	mu     sync.Mutex
	signed [][]byte
}

func (c *countingSigner) Sign(m []byte) ([]byte, error) {
	c.mu.Lock()
	c.signed = append(c.signed, m)
	c.mu.Unlock()

	return c.Signer.Sign(m)
}

// memRWSet is an in-memory ledger namespace used by the Fabric RWSet translator.
type memRWSet struct{ state map[string][]byte }

func (m *memRWSet) SetState(ns, k string, v []byte) error {
	m.state[ns+"|"+k] = v

	return nil
}
func (m *memRWSet) GetState(ns, k string) ([]byte, error) { return m.state[ns+"|"+k], nil }
func (m *memRWSet) DeleteState(ns, k string) error {
	delete(m.state, ns+"|"+k)

	return nil
}

// ledgerLoader reads input tokens from the (public, cleartext) fabtoken ledger.
type ledgerLoader struct {
	rws *memRWSet
}

func (l *ledgerLoader) GetTokens(_ context.Context, ids []*token2.ID) ([]*token2.Token, error) {
	kt := &keys.Translator{}
	var res []*token2.Token
	for _, id := range ids {
		k, err := kt.CreateOutputKey(id.TxId, id.Index)
		if err != nil {
			return nil, err
		}
		raw, _ := l.rws.GetState(fxNS, k)
		if len(raw) == 0 {
			return nil, errors.Errorf("token [%s] not on ledger", id)
		}
		out := &actions.Output{}
		if err := out.Deserialize(raw); err != nil {
			return nil, err
		}
		res = append(res, &token2.Token{Owner: out.Owner, Type: out.Type, Quantity: out.Quantity})
	}

	return res, nil
}

// appendTransfer mirrors token.Request.Transfer: it builds a transfer with the driver's
// TransferService over explicit inputs and appends the action and its metadata.
func appendTransfer(t *testing.T, req *token.Request, ts driver.TransferService, ids []*token2.ID, outs []*token2.Token) {
	t.Helper()
	action, meta, err := ts.Transfer(t.Context(), req.Anchor, nil, ids, outs, &driver.TransferOptions{})
	require.NoError(t, err)
	raw, err := action.Serialize()
	require.NoError(t, err)
	actionID := uint32(len(req.Actions.Actions)) //nolint:gosec
	req.Actions.Actions = append(req.Actions.Actions, &driver.TypedAction{Type: request.ActionType_ACTION_TYPE_TRANSFER, Raw: raw})
	req.Metadata.Actions = append(req.Metadata.Actions, &driver.ActionMetadataEntry{ActionID: actionID, TransferMetadata: meta})
}

// fxTTXTMS is the ttx-level TMS of Alice's node: it serves her signature service and wallet
// manager, and binds incoming requests to her token management service.
type fxTTXTMS struct {
	dep.TokenManagementServiceWithExtensions
	ms *token.ManagementService
	ss *token.SignatureService
	wm *token.WalletManager
}

func (f *fxTTXTMS) SigService() *token.SignatureService { return f.ss }
func (f *fxTTXTMS) WalletManager() *token.WalletManager { return f.wm }
func (f *fxTTXTMS) ID() token.TMSID                     { return f.ms.ID() }
func (f *fxTTXTMS) SetTokenManagementService(r *token.Request) error {
	r.SetTokenService(f.ms)

	return nil
}

type fxNetwork struct{ dep.Network }

func (fxNetwork) NewEnvelope() *network.Envelope { return nil }

func fxGetNetwork(string, string) (dep.Network, error) { return fxNetwork{}, nil }

func newFxTMS(t *testing.T, pp *setup.PublicParams, ws driver.WalletService, ip driver.IdentityProvider, loader fabv1.TokenLoader) (*token.ManagementService, *fabv1.TransferService, *fabv1.IssueService) {
	t.Helper()
	logger := logging.MustGetLogger("metadata-ids")
	ppm, err := common.NewPublicParamsManagerFromParams[*setup.PublicParams](pp)
	require.NoError(t, err)
	des := fabdriver.NewDeserializer()
	ts := fabv1.NewTransferService(logger, ppm, ws, loader, des)
	is := fabv1.NewIssueService(ppm, ws, des)
	tokens, err := fabv1.NewTokensService(pp, des)
	require.NoError(t, err)
	dtms := &drivermock.TokenManagerService{}
	dtms.PublicParamsManagerReturns(ppm)
	dtms.TransferServiceReturns(ts)
	dtms.IssueServiceReturns(is)
	dtms.TokensServiceReturns(tokens)
	dtms.WalletServiceReturns(ws)
	dtms.DeserializerReturns(des)
	dtms.IdentityProviderReturns(ip)
	dtms.AuthorizationReturns(common.NewStandardAuthorization(logger, pp, ws))
	vp := &tokenmock.VaultProvider{}
	vault := &drivermock.Vault{}
	vault.QueryEngineReturns(&drivermock.QueryEngine{})
	vp.VaultReturns(vault, nil)
	tl := logging.MustGetLogger("poc-tms")
	ms, err := token.NewManagementService(token.TMSID{Network: "fxnet", Channel: "fxch", Namespace: fxNS}, dtms, tl, vp, nil, nil)
	require.NoError(t, err)

	return ms, ts, is
}

// appendIssue builds an issue with the driver's IssueService and appends it, as token.Request.Issue does.
func appendIssue(t *testing.T, req *token.Request, is driver.IssueService, issuer token.Identity, typ token2.Type, value uint64, owner token.Identity) {
	t.Helper()
	action, meta, err := is.Issue(t.Context(), issuer, typ, []uint64{value}, [][]byte{owner}, &driver.IssueOptions{})
	require.NoError(t, err)
	raw, err := action.Serialize()
	require.NoError(t, err)
	actionID := uint32(len(req.Actions.Actions)) //nolint:gosec
	req.Actions.Actions = append(req.Actions.Actions, &driver.TypedAction{Type: request.ActionType_ACTION_TYPE_ISSUE, Raw: raw})
	req.Metadata.Actions = append(req.Metadata.Actions, &driver.ActionMetadataEntry{ActionID: actionID, IssueMetadata: meta})
}

// ---------------------------------------------------------------------------------------------
// Driver abstraction: fabtoken (cleartext) and zkatdlog/nogh/v1 (Pedersen commitments + ZK
// proofs). Both use x509 owners, which both drivers' deserializers accept.
// ---------------------------------------------------------------------------------------------

// fxNode is one FSC node's token management service over a driver.
type fxNode struct {
	ms       *token.ManagementService
	des      driver.Deserializer
	transfer func(t *testing.T, req *token.Request, ids []*token2.ID, outs []*token2.Token)
	issue    func(t *testing.T, req *token.Request, issuer token.Identity, typ token2.Type, value uint64, owner token.Identity)
}

type fxDrv struct {
	name        string
	init        func(t *testing.T, issuer token.Identity)
	putToken    func(t *testing.T, l *memRWSet, id *token2.ID, owner token.Identity, typ token2.Type, value uint64)
	newNode     func(t *testing.T, ws driver.WalletService, ip driver.IdentityProvider, l *memRWSet, known []*token2.ID) *fxNode
	validate    func(ctx context.Context, anchor string, raw []byte) ([]any, error)
	outputOwner func(t *testing.T, l *memRWSet, txID string, idx uint64) driver.Identity
}

func wrapDriverTMS(
	t *testing.T,
	ppm driver.PublicParamsManager,
	ts driver.TransferService,
	is driver.IssueService,
	tokens driver.TokensService,
	ws driver.WalletService,
	des driver.Deserializer,
	ip driver.IdentityProvider,
) *token.ManagementService {
	t.Helper()
	dtms := &drivermock.TokenManagerService{}
	dtms.PublicParamsManagerReturns(ppm)
	dtms.TransferServiceReturns(ts)
	dtms.IssueServiceReturns(is)
	dtms.TokensServiceReturns(tokens)
	dtms.WalletServiceReturns(ws)
	dtms.DeserializerReturns(des)
	dtms.IdentityProviderReturns(ip)
	dtms.AuthorizationReturns(common.NewStandardAuthorization(logging.MustGetLogger("metadata-ids"), ppm.PublicParameters(), ws))
	vp := &tokenmock.VaultProvider{}
	vault := &drivermock.Vault{}
	vault.QueryEngineReturns(&drivermock.QueryEngine{})
	vp.VaultReturns(vault, nil)
	tl := logging.MustGetLogger("poc-tms")
	ms, err := token.NewManagementService(token.TMSID{Network: "fxnet", Channel: "fxch", Namespace: fxNS}, dtms, tl, vp, nil, nil)
	require.NoError(t, err)

	return ms
}

func storeLedgerOutput(t *testing.T, l *memRWSet, id *token2.ID, raw []byte) {
	t.Helper()
	kt := &keys.Translator{}
	ok, err := kt.CreateOutputKey(id.TxId, id.Index)
	require.NoError(t, err)
	sn, err := kt.CreateOutputSNKey(id.TxId, id.Index, raw)
	require.NoError(t, err)
	require.NoError(t, l.SetState(fxNS, ok, raw))
	require.NoError(t, l.SetState(fxNS, sn, translator.NotEmpty))
}

func readLedgerOutput(t *testing.T, l *memRWSet, txID string, idx uint64) []byte {
	t.Helper()
	k, err := (&keys.Translator{}).CreateOutputKey(txID, idx)
	require.NoError(t, err)
	raw, _ := l.GetState(fxNS, k)

	return raw
}

func newFabtokenDrv() *fxDrv {
	d := &fxDrv{name: "fabtoken"}
	var pp *setup.PublicParams
	d.init = func(t *testing.T, issuer token.Identity) {
		t.Helper()
		var err error
		pp, err = setup.Setup(64)
		require.NoError(t, err)
		pp.AddIssuer(issuer)
	}
	d.putToken = func(t *testing.T, l *memRWSet, id *token2.ID, owner token.Identity, typ token2.Type, value uint64) {
		t.Helper()
		raw, err := (&actions.Output{Owner: owner, Type: typ, Quantity: token2.NewQuantityFromUInt64(value).Hex()}).Serialize()
		require.NoError(t, err)
		storeLedgerOutput(t, l, id, raw)
	}
	d.newNode = func(t *testing.T, ws driver.WalletService, ip driver.IdentityProvider, l *memRWSet, _ []*token2.ID) *fxNode {
		t.Helper()
		// fabtoken: inputs are read from the cleartext ledger
		ms, ts, is := newFxTMS(t, pp, ws, ip, &ledgerLoader{rws: l})

		return &fxNode{
			ms: ms, des: fabdriver.NewDeserializer(),
			transfer: func(t *testing.T, req *token.Request, ids []*token2.ID, outs []*token2.Token) {
				t.Helper()
				appendTransfer(t, req, ts, ids, outs)
			},
			issue: func(t *testing.T, req *token.Request, issuer token.Identity, typ token2.Type, value uint64, owner token.Identity) {
				t.Helper()
				appendIssue(t, req, is, issuer, typ, value, owner)
			},
		}
	}
	d.validate = func(ctx context.Context, anchor string, raw []byte) ([]any, error) {
		v := fabvalidator.NewValidator(logging.MustGetLogger("metadata-ids"), pp, fabdriver.NewDeserializer(), utils.DefaultResourceLimits(), nil, nil, nil)
		res, _, err := v.VerifyTokenRequestFromRaw(ctx, func(token2.ID) ([]byte, error) { return nil, nil }, driver.TokenRequestAnchor(anchor), raw)

		return res, err
	}
	d.outputOwner = func(t *testing.T, l *memRWSet, txID string, idx uint64) driver.Identity {
		t.Helper()
		raw := readLedgerOutput(t, l, txID, idx)
		if len(raw) == 0 {
			return nil
		}
		out := &actions.Output{}
		require.NoError(t, out.Deserialize(raw))
		t.Logf("RESULT [ledger] %s:%d = %s %s", txID[:8], idx, out.Quantity, out.Type)

		return out.Owner
	}

	return d
}

// zkLoader serves the tokens whose openings this node knows: ledger bytes plus the opening.
type zkLoader struct {
	l        *memRWSet
	format   token2.Format
	openings map[string][]byte
}

func (z *zkLoader) LoadTokens(_ context.Context, ids []*token2.ID) ([]zkv1.LoadedToken, error) {
	var res []zkv1.LoadedToken
	for _, id := range ids {
		k, err := (&keys.Translator{}).CreateOutputKey(id.TxId, id.Index)
		if err != nil {
			return nil, err
		}
		raw, _ := z.l.GetState(fxNS, k)
		md, ok := z.openings[id.String()]
		if len(raw) == 0 || !ok {
			return nil, errors.Errorf("token [%s] unknown to this node", id)
		}
		res = append(res, zkv1.LoadedToken{TokenFormat: z.format, Token: raw, Metadata: md})
	}

	return res, nil
}

func newZkatdlogDrv() *fxDrv {
	d := &fxDrv{name: "zkatdlog"}
	var pp *zksetup.PublicParams
	openings := map[string][]byte{} // opening of each ledger token, known to its creator and its owner
	d.init = func(t *testing.T, issuer token.Identity) {
		t.Helper()
		var err error
		// the PP must carry an idemix issuer key; owners here are x509, which the deserializer also accepts
		ipk, err := os.ReadFile("../../core/zkatdlog/nogh/v1/testdata/bn254/idemix/msp/IssuerPublicKey")
		require.NoError(t, err)
		pp, err = zksetup.Setup(32, ipk, mathlib.BN254)
		require.NoError(t, err)
		pp.AddIssuer(issuer)
	}
	d.putToken = func(t *testing.T, l *memRWSet, id *token2.ID, owner token.Identity, typ token2.Type, value uint64) {
		t.Helper()
		g1s, metas, err := zktoken.GetTokensWithWitness([]uint64{value}, typ, pp.PedersenGenerators, mathlib.Curves[pp.Curve], ppproto.HashID_HASH_ID_UNSPECIFIED)
		require.NoError(t, err)
		raw, err := (&zktoken.Token{Owner: owner, Data: g1s[0]}).Serialize()
		require.NoError(t, err)
		storeLedgerOutput(t, l, id, raw)
		md, err := metas[0].Serialize()
		require.NoError(t, err)
		openings[id.String()] = md
	}
	newDes := func(t *testing.T) driver.Deserializer {
		t.Helper()
		des, err := zkdriver.NewDeserializer(pp)
		require.NoError(t, err)

		return des
	}
	d.newNode = func(t *testing.T, ws driver.WalletService, ip driver.IdentityProvider, l *memRWSet, known []*token2.ID) *fxNode {
		t.Helper()
		logger := logging.MustGetLogger("metadata-ids")
		ppm, err := common.NewPublicParamsManagerFromParams[*zksetup.PublicParams](pp)
		require.NoError(t, err)
		des := newDes(t)
		tokens, err := zktoken.NewTokensService(logger, ppm, des)
		require.NoError(t, err)
		format, err := zktoken.SupportedTokenFormat(pp, pp.QuantityPrecision)
		require.NoError(t, err)
		mine := map[string][]byte{}
		for _, id := range known {
			mine[id.String()] = openings[id.String()]
		}
		ts := zkv1.NewTransferService(logger, ppm, ws, &zkLoader{l: l, format: format, openings: mine}, des, noop.NewTracerProvider(), tokens)
		is := zkv1.NewIssueService(logger, ppm, ws, des, tokens, nil)
		ms := wrapDriverTMS(t, ppm, ts, is, tokens, ws, des, ip)

		return &fxNode{
			ms: ms, des: des,
			transfer: func(t *testing.T, req *token.Request, ids []*token2.ID, outs []*token2.Token) {
				t.Helper()
				appendTransfer(t, req, ts, ids, outs)
			},
			issue: func(t *testing.T, req *token.Request, issuer token.Identity, typ token2.Type, value uint64, owner token.Identity) {
				t.Helper()
				appendIssue(t, req, is, issuer, typ, value, owner)
			},
		}
	}
	d.validate = func(ctx context.Context, anchor string, raw []byte) ([]any, error) {
		des, err := zkdriver.NewDeserializer(pp)
		if err != nil {
			return nil, err
		}
		v := zkvalidator.New(logging.MustGetLogger("metadata-ids"), pp, des, utils.DefaultResourceLimits(), nil, nil, nil)
		res, _, err := v.VerifyTokenRequestFromRaw(ctx, func(token2.ID) ([]byte, error) { return nil, nil }, driver.TokenRequestAnchor(anchor), raw)

		return res, err
	}
	d.outputOwner = func(t *testing.T, l *memRWSet, txID string, idx uint64) driver.Identity {
		t.Helper()
		raw := readLedgerOutput(t, l, txID, idx)
		if len(raw) == 0 {
			return nil
		}
		tok := &zktoken.Token{}
		require.NoError(t, tok.Deserialize(raw, pp.Curve))
		t.Logf("RESULT [ledger] %s:%d = commitment owned by %s", txID[:8], idx, driver.Identity(tok.Owner))

		return tok.Owner
	}

	return d
}

// signAll attaches the owners' real signatures to req, as CollectEndorsementsView would.
func signAll(t *testing.T, req *token.Request, signers ...*fxParty) {
	t.Helper()
	msg, err := req.MarshalToSign()
	require.NoError(t, err)
	sigmas := map[string][]byte{}
	for _, p := range signers {
		s, err := p.signer.Sign(msg)
		require.NoError(t, err)
		sigmas[p.id.UniqueID()] = s
	}
	require.True(t, req.AppendSignatures(sigmas), "all signatures present")
}

// commitOnLedger validates req with the driver's ledger validator and applies it with the translator.
func commitOnLedger(t *testing.T, drv *fxDrv, ledger *memRWSet, anchor string, req *token.Request) {
	t.Helper()
	raw, err := req.RequestToBytes()
	require.NoError(t, err)
	acts, err := drv.validate(t.Context(), anchor, raw)
	require.NoError(t, err, "ledger validation of [%s]", anchor)
	tr := translator.New(anchor, translator.NewRWSetWrapper(ledger, fxNS, anchor), &keys.Translator{})
	for _, a := range acts {
		require.NoError(t, tr.Write(t.Context(), a))
	}
}

func onLedger(t *testing.T, ledger *memRWSet, id *token2.ID) bool {
	t.Helper()
	k, err := (&keys.Translator{}).CreateOutputKey(id.TxId, id.Index)
	require.NoError(t, err)
	raw, _ := ledger.GetState(fxNS, k)

	return len(raw) != 0
}
