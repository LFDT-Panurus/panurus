/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package ttx_test

// Regression tests for GHSA-fp75-wf9h-gh57: the ttx acknowledgement (AcceptView.ack and
// EndorseView.ack) must not be a signature that the FSC remote view API accepts as a command.
//
// The tests run the real Panurus recipient code (ReceiveTransaction -> IsValid -> the
// AcceptCashView output check -> AcceptView / EndorseView) on a byte string that is at the same
// time a DER TransactionSer and a protobuf FSC protos.Command. The node identity, its signer and
// verifier come from FSC's id.Service and sig.Service; the key is loaded by oracleFileKMSDriver,
// a local copy of FSC's file KMS driver, which FSC v0.32 made internal.
//
// The ack is then checked by oracleViewServiceServer and oracleCheckAccessControl, a copy of
// FSC v0.32's view service command handling (internal/view/viewservice/grpc/server: ac.go,
// marshal.go, the header checks of server.go and the TLS binding of tls.go), because FSC v0.32
// made the real view service internal. The copy is simpler than FSC: for example, it accepts
// only the node's default identity as creator, while FSC also accepts the identities in
// fsc.view.remote.clients, and it has no replay guard. A change to FSC's real checks does not
// show up in these tests.
//
// Each test ends with the assertion that the registered view must NOT run.
// TestAckHarnessControl shows that the same harness does run the view when the node signs the
// raw polyglot bytes, so a passing test is not vacuous.
//
// Derived from the proof of concept in the advisory.

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/asn1"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"sync"
	"testing"
	"time"

	dmock "github.com/LFDT-Panurus/panurus/internal/mock"
	mock2 "github.com/LFDT-Panurus/panurus/internal/token/services/ttx/dep/mock"
	"github.com/LFDT-Panurus/panurus/internal/token/services/ttx/dep/wrapper"
	"github.com/LFDT-Panurus/panurus/token"
	"github.com/LFDT-Panurus/panurus/token/driver"
	"github.com/LFDT-Panurus/panurus/token/driver/protos-go/v1/request"
	tmock "github.com/LFDT-Panurus/panurus/token/mock"
	"github.com/LFDT-Panurus/panurus/token/services/ttx"
	"github.com/LFDT-Panurus/panurus/token/services/utils"
	token2 "github.com/LFDT-Panurus/panurus/token/token"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/errors"
	"github.com/hyperledger-labs/fabric-smart-client/platform/view"
	"github.com/hyperledger-labs/fabric-smart-client/platform/view/services/endpoint"
	commongrpc "github.com/hyperledger-labs/fabric-smart-client/platform/view/services/grpcconn"
	"github.com/hyperledger-labs/fabric-smart-client/platform/view/services/id"
	kmsdriver "github.com/hyperledger-labs/fabric-smart-client/platform/view/services/id/kms/driver"
	"github.com/hyperledger-labs/fabric-smart-client/platform/view/services/metrics/disabled"
	"github.com/hyperledger-labs/fabric-smart-client/platform/view/services/sig"
	protos "github.com/hyperledger-labs/fabric-smart-client/platform/view/services/viewservice/viewservicepb"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/peer"
	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// ---------------------------------------------------------------------------------------------
// FSC node identity, exactly as the SDK loads it (fsc.identity.cert/key.file, file KMS driver).

type oracleFSCConfig struct{ paths map[string]string }

func (c oracleFSCConfig) GetPath(k string) string      { return c.paths[k] }
func (oracleFSCConfig) GetStringSlice(string) []string { return nil } // no fsc.view.remote.clients
func (oracleFSCConfig) TranslatePath(p string) string  { return p }

type oracleNode struct {
	idp     *id.Service
	sig     *sig.Service
	certPEM []byte
}

func oracleNewECDSAKeyPair(t *testing.T) ([]byte, []byte) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "oracle-node"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(24 * time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		DNSNames:     []string{"localhost"},
		IPAddresses:  []net.IP{net.ParseIP("127.0.0.1")},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	require.NoError(t, err)
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyDER, err := x509.MarshalPKCS8PrivateKey(key)
	require.NoError(t, err)
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER})

	return certPEM, keyPEM
}

type oracleFileKMSDriver struct{}

func (oracleFileKMSDriver) Load(_ context.Context, c kmsdriver.Config) (*kmsdriver.Identity, error) {
	certPEM, err := os.ReadFile(c.GetPath("fsc.identity.cert.file"))
	if err != nil {
		return nil, err
	}
	keyPEM, err := os.ReadFile(c.GetPath("fsc.identity.key.file"))
	if err != nil {
		return nil, err
	}
	signer, err := sig.NewSigner(keyPEM)
	if err != nil {
		return nil, err
	}
	block, _ := pem.Decode(certPEM)
	if block == nil {
		return nil, x509.CertificateInvalidError{}
	}
	cert, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		return nil, err
	}
	verifier, err := sig.NewVerifier(cert.PublicKey)
	if err != nil {
		return nil, err
	}

	return &kmsdriver.Identity{ID: view.Identity(certPEM), Signer: signer, Verifier: verifier}, nil
}

func newOracleNode(t *testing.T) *oracleNode {
	t.Helper()
	certPEM, keyPEM := oracleNewECDSAKeyPair(t)
	dir := t.TempDir()
	certFile, keyFile := filepath.Join(dir, "cert.pem"), filepath.Join(dir, "key.pem")
	require.NoError(t, os.WriteFile(certFile, certPEM, 0o600))
	require.NoError(t, os.WriteFile(keyFile, keyPEM, 0o600))
	des := sig.NewMultiplexDeserializer()
	sigService := sig.NewService(des, nil, nil)
	idp, err := id.NewService(t.Context(), oracleFSCConfig{paths: map[string]string{
		"fsc.identity.cert.file": certFile,
		"fsc.identity.key.file":  keyFile,
	}}, sigService, nil, oracleFileKMSDriver{})
	require.NoError(t, err)

	return &oracleNode{idp: idp, sig: sigService, certPEM: certPEM}
}

// ---------------------------------------------------------------------------------------------
// A token management service whose request carries one transfer action with one 1-unit output
// owned by the recipient, as a genuine payment to the victim would. The driver layer is mocked
// (the same way token/request_composite_output_test.go does); the Panurus request code that
// extracts and checks outputs is real.

type oracleLedgerOutput struct{ owner token.Identity }

func (o *oracleLedgerOutput) Serialize() ([]byte, error) { return []byte("ledger-output"), nil }
func (o *oracleLedgerOutput) IsRedeem() bool             { return false }
func (o *oracleLedgerOutput) GetOwner() []byte           { return o.owner }

func newOraclePaymentTMS(t *testing.T, tmsID token.TMSID, recipient token.Identity) *token.ManagementService {
	t.Helper()
	ta := &dmock.TransferAction{}
	ta.NumInputsReturns(0)
	ta.NumOutputsReturns(1)
	ta.GetOutputsReturns([]driver.Output{&oracleLedgerOutput{owner: recipient}})
	ts := &dmock.TransferService{}
	ts.DeserializeTransferActionReturns(ta, nil)
	ts.VerifyTransferReturns(nil)
	tokens := &dmock.TokensService{}
	tokens.DeobfuscateReturns(&token2.Token{Owner: recipient, Type: "USD", Quantity: "0x1"}, nil, []driver.Identity{recipient}, token2.Format("fabtoken"), nil)
	ws := &dmock.WalletService{}
	ws.GetEIDAndRHReturns("victim-eid", "victim-rh", nil)
	pp := &dmock.PublicParameters{}
	pp.PrecisionReturns(64)
	ppm := &dmock.PublicParamsManager{}
	ppm.PublicParametersReturns(pp)
	dtms := &dmock.TokenManagerService{}
	dtms.TransferServiceReturns(ts)
	dtms.IssueServiceReturns(&dmock.IssueService{})
	dtms.TokensServiceReturns(tokens)
	dtms.WalletServiceReturns(ws)
	dtms.PublicParamsManagerReturns(ppm)
	vp := &tmock.VaultProvider{}
	vault := &dmock.Vault{}
	vault.QueryEngineReturns(&dmock.QueryEngine{})
	vp.VaultReturns(vault, nil)
	ms, err := token.NewManagementService(tmsID, dtms, nil, vp, nil, nil)
	require.NoError(t, err)

	return ms
}

type oracleRecipientCtx struct {
	ctx       *mock2.Context
	session   *mock2.Session
	ch        chan *view.Message
	storage   *mock2.Storage
	genuine   []byte // the honest serialization of the payment, as tx.Bytes() produces it
	recipient token.Identity
}

// newOracleRecipientCtx returns the victim's responder context: the node's FSC id.Service and
// sig.Service (used by AcceptView.ack and EndorseView.ack), ttx mocks for the rest.
func newOracleRecipientCtx(t *testing.T, node *oracleNode) *oracleRecipientCtx {
	t.Helper()
	tmsID := token.TMSID{Network: "a_network", Channel: "a_channel", Namespace: "a_namespace"}
	recipient := token.Identity("victim-recipient-pseudonym")
	paymentTMS := newOraclePaymentTMS(t, tmsID, recipient)

	tms := &mock2.TokenManagementServiceWithExtensions{}
	tms.NetworkReturns(tmsID.Network)
	tms.ChannelReturns(tmsID.Channel)
	tms.IDReturns(tmsID)
	tms.SetTokenManagementServiceStub = func(r *token.Request) error {
		r.SetTokenService(paymentTMS)

		return nil
	}
	req := token.NewRequest(nil, "an_anchor")
	req.Actions.Actions = []*driver.TypedAction{{Type: request.ActionType_ACTION_TYPE_TRANSFER, Raw: []byte("transfer: 1 USD to victim")}}
	req.Metadata.Actions = []*driver.ActionMetadataEntry{{
		ActionID: 0,
		TransferMetadata: &driver.TransferMetadata{
			Outputs: []*driver.TransferOutputMetadata{{
				OutputMetadata:  []byte("output-metadata"),
				OutputAuditInfo: []byte("output-audit-info"),
				Receivers:       []*driver.AuditableIdentity{{Identity: recipient, AuditInfo: []byte("recipient-audit-info")}},
			}},
		},
	}}
	tms.NewRequestReturns(req, nil)
	tmsp := &mock2.TokenManagementServiceProvider{}
	tmsp.TokenManagementServiceReturns(tms, nil)
	network := &mock2.Network{}
	network.ComputeTxIDReturns("an_anchor")
	np := &mock2.NetworkProvider{}
	np.GetNetworkReturns(network, nil)
	storage := &mock2.Storage{}
	storageProvider := &mock2.StorageProvider{}
	storageProvider.GetStorageReturns(storage, nil)
	limits := utils.ResourceLimitsProvider(utils.StaticResourceLimits(utils.DefaultResourceLimits()))
	metrics := ttx.NewMetrics(&disabled.Provider{})
	nip := wrapper.NewNetworkIdentityProvider(node.idp, node.sig)

	getService := func(v any) (any, error) {
		rt, ok := v.(reflect.Type)
		if !ok {
			return nil, errors.Errorf("unexpected service request [%T]", v)
		}
		switch rt.String() {
		case "*dep.TokenManagementServiceProvider":
			return tmsp, nil
		case "*dep.NetworkProvider":
			return np, nil
		case "*endpoint.Service":
			return &endpoint.Service{}, nil
		case "*ttx.StorageProvider":
			return storageProvider, nil
		case "*token.ResourceLimitsProvider":
			return limits, nil
		case "*ttx.Metrics":
			return metrics, nil
		case "*id.Service": // AcceptView.ack
			return node.idp, nil
		case "*sig.Service": // AcceptView.ack
			return node.sig, nil
		case "*dep.NetworkIdentityProvider": // EndorseView.ack
			return nip, nil
		default:
			return nil, errors.Errorf("service [%s] not registered in this test", rt.String())
		}
	}

	session := &mock2.Session{}
	ch := make(chan *view.Message, 4)
	session.ReceiveReturns(ch)
	ctx := &mock2.Context{}
	ctx.SessionReturns(session)
	ctx.ContextReturns(t.Context())
	ctx.GetServiceStub = getService
	ctx.RunViewStub = func(v view.View, _ ...view.RunViewOption) (any, error) { return v.Call(ctx) }

	// The attacker's node builds an honest 1-unit payment to the victim's recipient identity.
	tx, err := ttx.NewTransaction(ctx, []byte("attacker-network-signer"))
	require.NoError(t, err)
	genuine, err := tx.Bytes(t.Context())
	require.NoError(t, err)

	return &oracleRecipientCtx{ctx: ctx, session: session, ch: ch, storage: storage, genuine: genuine, recipient: recipient}
}

// ---------------------------------------------------------------------------------------------
// Polyglot construction. Both layouts keep every TransactionSer field except the Nonce
// byte-identical to the genuine encoding; the Nonce carries the protobuf Command fields.

// splitTxSer returns the genuine DER fields after the Nonce (Creator..Envelope).
func splitTxSer(t *testing.T, genuine []byte) []byte {
	t.Helper()
	var outer asn1.RawValue
	rest, err := asn1.Unmarshal(genuine, &outer)
	require.NoError(t, err)
	require.Empty(t, rest)
	require.Equal(t, asn1.TagSequence, outer.Tag)
	var nonce asn1.RawValue
	tail, err := asn1.Unmarshal(outer.Bytes, &nonce)
	require.NoError(t, err)
	require.Equal(t, asn1.TagOctetString, nonce.Tag)

	return tail
}

func randBytes(t *testing.T, n int) []byte {
	t.Helper()
	b := make([]byte, n)
	_, err := rand.Read(b)
	require.NoError(t, err)

	return b
}

// layoutA:
//
//	30 82 HH LL | 04 82 AA BB | nonce | tail       with HH,LL >= 0x80, AA in [1,0x7f], BB < 0x80
//
// protobuf: 0x30 = field 6 varint, value bytes 82 HH LL 04; 82 AA = field AA<<4 length-delimited,
// length BB, skips BB nonce bytes; then the Command core; then 0x7a (field 15, bytes) swallows the
// rest. The SEQUENCE content must be 0x8080..0xffff bytes long (>= 32,896).
func layoutA(t *testing.T, genuine, core []byte) []byte {
	t.Helper()
	tail := splitTxSer(t, genuine)
	for n := 0x100; n <= 0x7f7f; n++ {
		aa, bb := n>>8, n&0xff
		if bb >= 0x80 {
			continue
		}
		total := 4 + n + len(tail)
		hh, ll := total>>8, total&0xff
		if total > 0xffff || hh < 0x80 || ll < 0x80 {
			continue
		}
		prefix := bb + len(core) + 1
		for _, vl := range []int{3, 2, 4} {
			swallow := total - 4 - prefix - vl
			if swallow < 0 || protowire.SizeVarint(uint64(swallow)) != vl {
				continue
			}
			pad := n - prefix - vl
			if pad < 0 {
				continue
			}
			nonce := randBytes(t, bb)
			nonce = append(nonce, core...)
			nonce = append(nonce, 0x7a)
			nonce = protowire.AppendVarint(nonce, uint64(swallow))
			nonce = append(nonce, make([]byte, pad)...)
			require.Len(t, nonce, n)
			out := []byte{0x30, 0x82, byte(hh), byte(ll), 0x04, 0x82, byte(aa), byte(bb)}
			out = append(out, nonce...)
			t.Logf("layout A: SEQUENCE content %d bytes; protobuf: field 6 varint (82 %02x %02x 04), unknown field %d (wire type 2, length %d), core %d bytes, field 15 swallows %d bytes",
				total, hh, ll, aa<<4, bb, len(core), swallow)

			return append(out, tail...)
		}
	}
	t.Fatal("layout A: no layout found")

	return nil
}

// layoutB:
//
//	30 82 HH LL | 04 82 NH NL | nonce | tail       with HH < 0x80, LL an unknown wire-type-2 tag
//
// protobuf: 0x30 = field 6 varint, value 82 HH; LL = unknown length-delimited field whose length
// byte is the Nonce tag 04, so it skips 82 NH NL nonce[0]; the Command core starts at nonce[1];
// then 0x7a swallows the rest. The SEQUENCE content can be as small as 0x100 bytes.
func layoutB(t *testing.T, genuine, core []byte) []byte {
	t.Helper()
	tail := splitTxSer(t, genuine)
	okTag := func(ll int) bool {
		if ll >= 0x80 || ll&7 != 2 {
			return false
		}
		f := ll >> 3

		return f != 0 && f != 1 && f != 3 // a valid field number, not Command.header, not Command.callView
	}
	for n := 1 + len(core) + 1 + 1; n <= 0xffff; n++ {
		if n < 0x100 {
			continue // two-byte DER length form for the Nonce
		}
		total := 4 + n + len(tail)
		hh, ll := total>>8, total&0xff
		if total > 0x7fff || hh == 0 || hh >= 0x80 || !okTag(ll) {
			continue
		}
		prefix := 1 + len(core) + 1 // nonce[0] (skipped), core, 0x7a
		for _, vl := range []int{1, 2, 3} {
			swallow := total - 4 - prefix - vl
			if swallow < 0 || protowire.SizeVarint(uint64(swallow)) != vl {
				continue
			}
			pad := n - prefix - vl
			if pad < 0 {
				continue
			}
			nonce := []byte{0x00}
			nonce = append(nonce, core...)
			nonce = append(nonce, 0x7a)
			nonce = protowire.AppendVarint(nonce, uint64(swallow))
			nonce = append(nonce, make([]byte, pad)...)
			require.Len(t, nonce, n)
			out := []byte{0x30, 0x82, byte(hh), byte(ll), 0x04, 0x82, byte(n >> 8), byte(n & 0xff)}
			out = append(out, nonce...)
			t.Logf("layout B: SEQUENCE content %d bytes; protobuf: field 6 varint (82 %02x), unknown field %d (wire type 2, length 04) skips [82 %02x %02x 00], core %d bytes, field 15 swallows %d bytes",
				total, hh, ll>>3, n>>8, n&0xff, len(core), swallow)

			return append(out, tail...)
		}
	}
	t.Fatal("layout B: no layout found")

	return nil
}

// commandCore is the protobuf encoding of Command{Header, CallView}: fields 1 and 3.
func commandCore(t *testing.T, creator view.Identity, tlsCertHash []byte, fid string, input []byte) []byte {
	t.Helper()
	cmd := &protos.Command{
		Header: &protos.Header{
			Timestamp:   timestamppb.Now(),
			Nonce:       randBytes(t, 24),
			Creator:     creator,
			TlsCertHash: tlsCertHash,
		},
		Payload: &protos.Command_CallView{CallView: &protos.CallView{Fid: fid, Input: input}},
	}
	raw, err := proto.Marshal(cmd)
	require.NoError(t, err)

	return raw
}

// ---------------------------------------------------------------------------------------------
// The victim's FSC view service: real Server, AccessControlChecker, ResponseMarshaler,
// InstallViewHandler, view.Manager with the real context factory and view.Registry, and a
// registered factory "transfer" standing in for the application's transfer view.

type oracleViewRecorder struct {
	mu    sync.Mutex
	runs  int
	input []byte
	me    view.Identity
}

func oracleUnmarshalCommand(raw []byte) (*protos.Command, error) {
	cmd := &protos.Command{}
	if err := proto.Unmarshal(raw, cmd); err != nil {
		return nil, err
	}
	if cmd.Header == nil {
		return nil, errors.New("command header is nil")
	}

	return cmd, nil
}

func oracleCheckAccessControl(node *oracleNode, sc *protos.SignedCommand, cmd *protos.Command) error {
	creator := view.Identity(cmd.GetHeader().GetCreator())
	if len(creator) == 0 {
		return errors.New("empty creator")
	}
	if !creator.Equal(node.idp.DefaultIdentity()) {
		return errors.Errorf("identity [%s] is not recognized", creator.UniqueID())
	}
	v, err := node.sig.GetVerifier(creator)
	if err != nil {
		return err
	}

	return v.Verify(sc.Command, sc.Signature)
}

type oracleViewServiceServer struct {
	protos.UnimplementedViewServiceServer
	node *oracleNode
	rec  *oracleViewRecorder
}

func (s *oracleViewServiceServer) ProcessCommand(ctx context.Context, sc *protos.SignedCommand) (*protos.SignedCommandResponse, error) {
	errResp := func(msg string) (*protos.SignedCommandResponse, error) {
		raw, err := proto.Marshal(&protos.CommandResponse{
			Payload: &protos.CommandResponse_Err{Err: &protos.Error{Message: msg}},
		})
		if err != nil {
			return nil, err
		}

		return &protos.SignedCommandResponse{Response: raw}, nil
	}

	cmd, err := oracleUnmarshalCommand(sc.Command)
	if err != nil {
		return errResp(err.Error())
	}
	if ts := cmd.GetHeader().GetTimestamp(); ts != nil {
		if d := time.Since(ts.AsTime()); d > 15*time.Minute || d < -15*time.Minute {
			return errResp("command timestamp outside allowed window")
		}
	}
	if p, ok := peer.FromContext(ctx); ok && p.AuthInfo != nil {
		if tlsInfo, ok := p.AuthInfo.(credentials.TLSInfo); ok && len(tlsInfo.State.VerifiedChains) > 0 && len(tlsInfo.State.VerifiedChains[0]) > 0 {
			h := sha256.Sum256(tlsInfo.State.VerifiedChains[0][0].Raw)
			if string(cmd.GetHeader().GetTlsCertHash()) != string(h[:]) {
				return errResp("TLS certificate hash mismatch")
			}
		}
	}
	if err := oracleCheckAccessControl(s.node, sc, cmd); err != nil {
		return errResp(err.Error())
	}
	cv := cmd.GetCallView()
	if cv == nil || cv.Fid != "transfer" {
		return errResp("view not found")
	}
	s.rec.mu.Lock()
	s.rec.runs++
	s.rec.input = append([]byte(nil), cv.Input...)
	s.rec.me = s.node.idp.DefaultIdentity()
	s.rec.mu.Unlock()
	raw, err := proto.Marshal(&protos.CommandResponse{
		Payload: &protos.CommandResponse_CallViewResponse{
			CallViewResponse: &protos.CallViewResponse{Result: []byte("EXECUTED:" + string(cv.Input))},
		},
	})
	if err != nil {
		return nil, err
	}

	return &protos.SignedCommandResponse{Response: raw}, nil
}

func newOracleViewService(t *testing.T, node *oracleNode) (*oracleViewServiceServer, *oracleViewRecorder) {
	t.Helper()
	rec := &oracleViewRecorder{}

	return &oracleViewServiceServer{node: node, rec: rec}, rec
}

func decodeResponse(t *testing.T, resp *protos.SignedCommandResponse) *protos.CommandResponse {
	t.Helper()
	require.NotNil(t, resp)
	cr := &protos.CommandResponse{}
	require.NoError(t, proto.Unmarshal(resp.Response, cr))

	return cr
}

// ---------------------------------------------------------------------------------------------
// Victim responder flow helpers.

// acceptFlow runs the reference recipient responder (integration/token/fungible/views/accept.go
// AcceptCashView, after RespondRequestRecipientIdentity) on the bytes the attacker distributes,
// and returns the ack signature the victim sent back.
func acceptFlow(t *testing.T, rc *oracleRecipientCtx, distributed []byte) []byte {
	t.Helper()
	ttx.LiftNonceCap(t) // the ack must hold even if a peer-chosen nonce gets through
	rc.ch <- &view.Message{Payload: mustEnvelopeBytes(t, ttx.TypeTransaction, &ttx.TransactionPayload{Raw: distributed})}

	tx, err := ttx.ReceiveTransaction(rc.ctx, ttx.WithTimeout(5*time.Second)) // includes tx.IsValid
	require.NoError(t, err, "ReceiveTransaction (NewTransactionFromBytes + IsValid) must accept the polyglot")
	require.Equal(t, distributed, tx.FromRaw, "FromRaw must be the peer's bytes")

	// AcceptCashView's business check
	outputs, err := tx.Outputs(rc.ctx.Context())
	require.NoError(t, err)
	require.Positive(t, outputs.Count())
	require.Positive(t, outputs.ByRecipient(rc.recipient).Count())
	t.Logf("recipient checks passed: tx id [%s], tms [%s], outputs [%d], outputs to me [%d], nonce len [%d]",
		tx.ID(), tx.TMSID(), outputs.Count(), outputs.ByRecipient(rc.recipient).Count(), len(tx.TxID.Nonce))

	before := rc.session.SendCallCount()
	_, err = rc.ctx.RunView(ttx.NewAcceptView(tx))
	// cacheRequest runs after the ack and needs the tokens service, which this unit test does
	// not provide; any error here must come from that step, after the ack has been sent.
	if err != nil {
		t.Logf("AcceptView returned after the ack: %v", err)
		require.Contains(t, err.Error(), "failed caching request")
	}
	require.Equal(t, 1, rc.storage.AppendCallCount(), "StoreTransactionRecords ran")
	require.Equal(t, before+1, rc.session.SendCallCount(), "AcceptView sent exactly one message (the ack)")
	_, wire := rc.session.SendArgsForCall(before)
	body := mustUnwrapBody(t, wire, ttx.TypeSignature)
	sp := &ttx.SignaturePayload{}
	require.NoError(t, json.Unmarshal(body, sp))

	return sp.Signature
}

// ---------------------------------------------------------------------------------------------
// Tests

func TestAcceptAckIsNotAnFSCCommandSignature(t *testing.T) {
	for _, layout := range []struct {
		name  string
		build func(*testing.T, []byte, []byte) []byte
	}{{"layout-A", layoutA}, {"layout-B", layoutB}} {
		t.Run(layout.name, func(t *testing.T) {
			node := newOracleNode(t)
			victimID := node.idp.DefaultIdentity()
			t.Logf("victim node identity: %d bytes, equal to the PEM file: %v", len(victimID), string(victimID) == string(node.certPEM))

			// the attacker's own client TLS certificate, used only in the mTLS case
			attackerTLSPEM, _ := oracleNewECDSAKeyPair(t)
			blk, _ := pem.Decode(attackerTLSPEM)
			attackerTLS, err := x509.ParseCertificate(blk.Bytes)
			require.NoError(t, err)
			attackerTLSHash := sha256.Sum256(attackerTLS.Raw)

			cases := []struct {
				name    string
				tlsHash []byte
				peerCtx func() context.Context
			}{
				{"plain-connection", nil, func() context.Context {
					return peer.NewContext(t.Context(), &peer.Peer{Addr: &net.TCPAddr{IP: net.IPv4(10, 0, 0, 66), Port: 4242}})
				}},
				{"server-TLS-no-client-cert(clientAuthRequired=false default)", nil, func() context.Context {
					return peer.NewContext(t.Context(), &peer.Peer{Addr: &net.TCPAddr{IP: net.IPv4(10, 0, 0, 66), Port: 4242},
						AuthInfo: credentials.TLSInfo{State: tls.ConnectionState{HandshakeComplete: true}}})
				}},
				{"mTLS-attacker-cert-verified(clientAuthRequired=true)", attackerTLSHash[:], func() context.Context {
					return peer.NewContext(t.Context(), &peer.Peer{Addr: &net.TCPAddr{IP: net.IPv4(10, 0, 0, 66), Port: 4242},
						AuthInfo: credentials.TLSInfo{State: tls.ConnectionState{HandshakeComplete: true,
							PeerCertificates: []*x509.Certificate{attackerTLS}, VerifiedChains: [][]*x509.Certificate{{attackerTLS}}}}})
				}},
			}
			for _, c := range cases {
				t.Run(c.name, func(t *testing.T) {
					ttx.LiftNonceCap(t)
					rc := newOracleRecipientCtx(t, node)
					viewInput := []byte(`{"Wallet":"","Type":"USD","Amount":1000,"Recipient":"mallory"}`)
					core := commandCore(t, victimID, c.tlsHash, "transfer", viewInput)
					poly := layout.build(t, rc.genuine, core)
					t.Logf("genuine tx %d bytes; polyglot %d bytes; first bytes %s; command core %d bytes",
						len(rc.genuine), len(poly), hex.EncodeToString(poly[:12]), len(core))

					// (1) Panurus decodes the polyglot to the same payload as the genuine tx, except the nonce
					gtx, err := ttx.NewTransactionFromBytes(rc.ctx, rc.genuine)
					require.NoError(t, err)
					ptx, err := ttx.NewTransactionFromBytes(rc.ctx, poly)
					require.NoError(t, err, "Panurus decoder must accept the polyglot")
					require.Equal(t, gtx.ID(), ptx.ID())
					require.Equal(t, gtx.TMSID(), ptx.TMSID())
					require.Equal(t, gtx.TxID.Creator, ptx.TxID.Creator)
					require.Equal(t, gtx.Signer, ptx.Signer)
					gReq, err := gtx.Request().Bytes()
					require.NoError(t, err)
					pReq, err := ptx.Request().Bytes()
					require.NoError(t, err)
					require.Equal(t, gReq, pReq, "token request is byte-identical")
					require.NotEqual(t, gtx.TxID.Nonce, ptx.TxID.Nonce)

					// (2) FSC parses the very same bytes as a Command from the victim node
					cmd, err := oracleUnmarshalCommand(poly)
					require.NoError(t, err, "FSC proto.Unmarshal must accept the polyglot")
					require.Equal(t, []byte(victimID), cmd.GetHeader().GetCreator())
					require.Equal(t, "transfer", cmd.GetCallView().GetFid())
					require.Equal(t, viewInput, cmd.GetCallView().GetInput())
					require.Equal(t, c.tlsHash, cmd.GetHeader().GetTlsCertHash())
					t.Logf("FSC Command: creator=%d bytes (victim identity), fid=%q, input=%q, ts=%s, nonce=%d bytes, tls_cert_hash=%x, unknown fields=%d bytes",
						len(cmd.GetHeader().GetCreator()), cmd.GetCallView().GetFid(), cmd.GetCallView().GetInput(),
						cmd.GetHeader().GetTimestamp().AsTime().Format(time.RFC3339), len(cmd.GetHeader().GetNonce()),
						cmd.GetHeader().GetTlsCertHash(), len(cmd.ProtoReflect().GetUnknown()))

					// (3) the victim's recipient flow signs exactly those bytes with its node identity
					ack := acceptFlow(t, rc, poly)
					verifier, err := node.sig.GetVerifier(victimID)
					require.NoError(t, err)
					require.NoError(t, verifier.Verify(ackOf(t, rc.ctx, rc.genuine, poly), ack), "ack signs the domain-separated digest")
					require.Error(t, verifier.Verify(poly, ack), "ack is not a signature over the peer's bytes")
					t.Logf("ack: %d-byte signature over the digest of the %d polyglot bytes under the node's default identity", len(ack), len(poly))

					// (4) FSC access control and the full view service
					sc := &protos.SignedCommand{Command: poly, Signature: ack}
					acErr := oracleCheckAccessControl(node, sc, cmd)
					t.Logf("AccessControlChecker.Check: %v", acErr)

					srv, rec := newOracleViewService(t, node)
					resp, err := srv.ProcessCommand(c.peerCtx(), sc)
					require.NoError(t, err)
					cr := decodeResponse(t, resp)
					if e := cr.GetErr(); e != nil {
						t.Logf("ProcessCommand refused: %s", e.GetMessage())
					} else {
						t.Logf("ProcessCommand result: %q; view runs=%d, input=%q, view ran as node identity: %v",
							cr.GetCallViewResponse().GetResult(), rec.runs, rec.input, rec.me.Equal(victimID))
					}

					// correct behaviour: a payment acknowledgement must not authorize a view call
					require.Error(t, acErr, "the ack must not verify as an FSC command signature")
					require.Zero(t, rec.runs, "the view service must not run a view on the strength of a ttx ack")
				})
			}
		})
	}
}

// Controls: the ack of an honest transaction is not usable, and the AccessControlChecker does
// enforce the creator signature (an attacker-signed polyglot is refused).
func TestAckControls(t *testing.T) {
	node := newOracleNode(t)
	victimID := node.idp.DefaultIdentity()

	// honest bytes, honest ack
	rc := newOracleRecipientCtx(t, node)
	ack := acceptFlow(t, rc, rc.genuine)
	cmd, err := oracleUnmarshalCommand(rc.genuine)
	t.Logf("honest tx as Command: err=%v header=%v", err, cmd.GetHeader())
	srv, rec := newOracleViewService(t, node)
	resp, err := srv.ProcessCommand(t.Context(), &protos.SignedCommand{Command: rc.genuine, Signature: ack})
	require.NoError(t, err)
	t.Logf("honest ack submitted as command: %s", decodeResponse(t, resp).GetErr().GetMessage())
	require.Zero(t, rec.runs)

	// polyglot with the victim as creator but signed by the attacker's own key
	rc2 := newOracleRecipientCtx(t, node)
	poly := layoutB(t, rc2.genuine, commandCore(t, victimID, nil, "transfer", nil))
	attacker := newOracleNode(t)
	signer, err := attacker.sig.GetSigner(attacker.idp.DefaultIdentity())
	require.NoError(t, err)
	forged, err := signer.Sign(poly)
	require.NoError(t, err)
	resp, err = srv.ProcessCommand(t.Context(), &protos.SignedCommand{Command: poly, Signature: forged})
	require.NoError(t, err)
	msg := decodeResponse(t, resp).GetErr().GetMessage()
	t.Logf("attacker-signed polyglot: %s", msg)
	require.Contains(t, msg, "signature not valid")
	require.Zero(t, rec.runs)
}

// EndorseView variant: the victim is a required signer (here an issuer the request names); the
// attacker's SignatureRequest and the distributed transaction both carry the polyglot, so
// validateEndorsedTransaction (same nonce, creator, request) passes and EndorseView.ack signs it.
func TestEndorseAckIsNotAnFSCCommandSignature(t *testing.T) {
	node := newOracleNode(t)
	victimID := node.idp.DefaultIdentity()

	testCtx := newTestEndorseViewContext(t, &TestEndorseViewContextInput{QueueNothing: true})
	base := testCtx.ctx.GetServiceStub
	nip := wrapper.NewNetworkIdentityProvider(node.idp, node.sig)
	testCtx.ctx.GetServiceStub = func(v any) (any, error) {
		if rt, ok := v.(reflect.Type); ok && rt.String() == "*dep.NetworkIdentityProvider" {
			return nip, nil
		}

		return base(v)
	}

	ttx.LiftNonceCap(t)
	viewInput := []byte(`{"Amount":1000,"Recipient":"mallory"}`)
	poly := layoutB(t, testCtx.txRaw, commandCore(t, victimID, nil, "transfer", viewInput))
	testCtx.ch <- &view.Message{Payload: mustEnvelopeBytes(t, ttx.TypeSignatureRequest, &ttx.SignatureRequest{TX: poly, Signer: view.Identity("an_issuer")})}
	testCtx.ch <- &view.Message{Payload: mustEnvelopeBytes(t, ttx.TypeTransaction, &ttx.TransactionPayload{Raw: poly})}

	tx, err := ttx.ReceiveTransaction(testCtx.ctx, ttx.WithTimeout(5*time.Second))
	require.NoError(t, err)
	require.Equal(t, poly, tx.FromRaw)
	_, err = ttx.NewEndorseView(tx).Call(testCtx.ctx)
	require.NoError(t, err)
	n := testCtx.session.SendCallCount()
	require.Equal(t, 2, n, "token signature, then the ack")
	_, wire := testCtx.session.SendArgsForCall(n - 1)
	sp := &ttx.SignaturePayload{}
	require.NoError(t, json.Unmarshal(mustUnwrapBody(t, wire, ttx.TypeSignature), sp))
	t.Logf("EndorseView ack: %d bytes over %d polyglot bytes", len(sp.Signature), len(poly))
	verifier, err := node.sig.GetVerifier(victimID)
	require.NoError(t, err)
	require.NoError(t, verifier.Verify(ackOf(t, testCtx.ctx, testCtx.txRaw, poly), sp.Signature), "ack signs the domain-separated digest")
	require.Error(t, verifier.Verify(poly, sp.Signature), "ack is not a signature over the peer's bytes")

	cmd, err := oracleUnmarshalCommand(poly)
	require.NoError(t, err)
	sc := &protos.SignedCommand{Command: poly, Signature: sp.Signature}
	acErr := oracleCheckAccessControl(node, sc, cmd)
	t.Logf("AccessControlChecker.Check: %v", acErr)
	srv, rec := newOracleViewService(t, node)
	resp, err := srv.ProcessCommand(t.Context(), sc)
	require.NoError(t, err)
	cr := decodeResponse(t, resp)
	t.Logf("ProcessCommand: err=%q result=%q runs=%d input=%q as node=%v", cr.GetErr().GetMessage(), cr.GetCallViewResponse().GetResult(), rec.runs, rec.input, rec.me.Equal(victimID))

	require.Error(t, acErr, "the endorse ack must not verify as an FSC command signature")
	require.Zero(t, rec.runs, "the view service must not run a view on the strength of an endorse ack")
}

// The same attack over a real gRPC listener on loopback, configured like the FSC defaults /
// NWO template: TLS on, clientAuthRequired false, no clientRootCAs. The attacker connects
// without a client certificate.
func TestAcceptAckIsRefusedByRealGRPCListener(t *testing.T) {
	node := newOracleNode(t)
	victimID := node.idp.DefaultIdentity()
	rc := newOracleRecipientCtx(t, node)
	poly := layoutB(t, rc.genuine, commandCore(t, victimID, nil, "transfer", []byte(`{"Amount":1000}`)))
	ack := acceptFlow(t, rc, poly)

	srv, rec := newOracleViewService(t, node)
	tlsCert, tlsKey := oracleNewECDSAKeyPair(t)
	gs, err := commongrpc.NewServer("127.0.0.1:0", commongrpc.ServerConfig{
		SecOpts: commongrpc.SecureOptions{UseTLS: true, Certificate: tlsCert, Key: tlsKey, RequireClientCert: false},
	})
	require.NoError(t, err)
	protos.RegisterViewServiceServer(gs.Server(), srv)
	go func() { _ = gs.Start() }()
	defer func() { _ = gs.Stop(t.Context()) }()

	conn, err := grpc.NewClient(gs.Address(), grpc.WithTransportCredentials(credentials.NewTLS(&tls.Config{InsecureSkipVerify: true}))) //nolint:gosec // the attacker does not care who the server is
	require.NoError(t, err)
	defer func() { _ = conn.Close() }()
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	resp, err := protos.NewViewServiceClient(conn).ProcessCommand(ctx, &protos.SignedCommand{Command: poly, Signature: ack})
	require.NoError(t, err)
	cr := decodeResponse(t, resp)
	t.Logf("gRPC %s: err=%q result=%q runs=%d as node=%v", gs.Address(), cr.GetErr().GetMessage(), cr.GetCallViewResponse().GetResult(), rec.runs, rec.me.Equal(victimID))

	require.Zero(t, rec.runs, "the view service must not run a view on the strength of a ttx ack")
}

// TestAckHarnessControl shows that the harness above is able to detect the bug: when the node
// signs the raw polyglot bytes, as the ack did before the fix, the view service runs the
// attacker's view as the node. The ack itself no longer does that.
func TestAckHarnessControl(t *testing.T) {
	node := newOracleNode(t)
	victimID := node.idp.DefaultIdentity()
	rc := newOracleRecipientCtx(t, node)
	poly := layoutB(t, rc.genuine, commandCore(t, victimID, nil, "transfer", []byte(`{"Amount":1000}`)))

	signer, err := node.sig.GetSigner(victimID)
	require.NoError(t, err)
	legacy, err := signer.Sign(poly) // what the ack signed before the fix
	require.NoError(t, err)

	srv, rec := newOracleViewService(t, node)
	resp, err := srv.ProcessCommand(t.Context(), &protos.SignedCommand{Command: poly, Signature: legacy})
	require.NoError(t, err)
	require.Empty(t, decodeResponse(t, resp).GetErr().GetMessage())
	require.Equal(t, 1, rec.runs, "a raw signature over the polyglot runs the view: the harness can see the bug")
	require.True(t, rec.me.Equal(victimID))

	// the real ack over the same bytes does not
	rc2 := newOracleRecipientCtx(t, node)
	poly2 := layoutB(t, rc2.genuine, commandCore(t, victimID, nil, "transfer", []byte(`{"Amount":1000}`)))
	ack := acceptFlow(t, rc2, poly2)
	srv2, rec2 := newOracleViewService(t, node)
	resp, err = srv2.ProcessCommand(t.Context(), &protos.SignedCommand{Command: poly2, Signature: ack})
	require.NoError(t, err)
	require.Contains(t, decodeResponse(t, resp).GetErr().GetMessage(), "signature not valid")
	require.Zero(t, rec2.runs)
}

// TestAckOverItsOwnDigestIsNotACommand checks that the bytes that the ack signs cannot be used
// as a command either: the digest does not parse into a command with a creator.
func TestAckOverItsOwnDigestIsNotACommand(t *testing.T) {
	node := newOracleNode(t)
	victimID := node.idp.DefaultIdentity()
	rc := newOracleRecipientCtx(t, node)
	poly := layoutB(t, rc.genuine, commandCore(t, victimID, nil, "transfer", []byte(`{"Amount":1000}`)))
	ack := acceptFlow(t, rc, poly)

	digest := ackOf(t, rc.ctx, rc.genuine, poly)
	srv, rec := newOracleViewService(t, node)
	resp, err := srv.ProcessCommand(t.Context(), &protos.SignedCommand{Command: digest, Signature: ack})
	require.NoError(t, err)
	require.NotEmpty(t, decodeResponse(t, resp).GetErr().GetMessage(), "the signed digest must be refused as a command")
	require.Zero(t, rec.runs)

	// and for many inputs, the digest never carries a command header with a creator
	for i := range 2000 {
		d := ttx.AckMessage(token.TMSID{Network: "n", Namespace: "ns"}, "tx", randBytes(t, 1+i%97))
		if cmd, err := oracleUnmarshalCommand(d); err == nil {
			require.Empty(t, cmd.GetHeader().GetCreator(), "digest %x parsed as a command with a creator", d)
		}
	}
}

// ackOf returns the digest that the ack over raw signs, for the transaction that genuine encodes.
func ackOf(t *testing.T, ctx view.Context, genuine, raw []byte) []byte {
	t.Helper()
	tx, err := ttx.NewTransactionFromBytes(ctx, genuine)
	require.NoError(t, err)

	return ttx.AckMessage(tx.TMSID(), tx.ID(), raw)
}

// distribute runs the sender side for the transaction that raw encodes.
func distribute(t *testing.T, recipientCtx view.Context, ctx view.Context, s view.Session, longTerm view.Identity, raw []byte) ([]byte, error) {
	t.Helper()
	tx, err := ttx.NewTransactionFromBytes(recipientCtx, raw)
	require.NoError(t, err)

	return ttx.DistributeTxToParty(ctx, s, longTerm, tx.TMSID(), tx.ID(), raw)
}

// newSenderCtx returns the initiator's context for distributeTxToParty: the FSC sig.Service
// of the node that verifies the ack, and a session that delivers ack to the sender.
func newSenderCtx(t *testing.T, node *oracleNode, ack []byte) (*mock2.Context, *mock2.Session) {
	t.Helper()
	session := &mock2.Session{}
	ch := make(chan *view.Message, 1)
	if ack != nil {
		ch <- &view.Message{Payload: mustEnvelopeBytes(t, ttx.TypeSignature, &ttx.SignaturePayload{Signature: ack})}
	}
	session.ReceiveReturns(ch)
	ctx := &mock2.Context{}
	ctx.ContextReturns(t.Context())
	ctx.GetServiceStub = func(v any) (any, error) {
		if rt, ok := v.(reflect.Type); ok && rt.String() == "*sig.Service" {
			return node.sig, nil
		}

		return nil, errors.Errorf("service [%v] not registered in this test", v)
	}

	return ctx, session
}

// TestDistributionVerifiesTheAck checks the sender side: an ack that AcceptView produces is
// accepted by CollectEndorsementsView, and any other signature is refused.
func TestDistributionVerifiesTheAck(t *testing.T) {
	node := newOracleNode(t)
	victimID := node.idp.DefaultIdentity()
	rc := newOracleRecipientCtx(t, node)
	signer, err := node.sig.GetSigner(victimID)
	require.NoError(t, err)

	t.Run("accepts the ack AcceptView sends", func(t *testing.T) {
		ack := acceptFlow(t, rc, rc.genuine)
		ctx, session := newSenderCtx(t, node, ack)
		got, err := distribute(t, rc.ctx, ctx, session, victimID, rc.genuine)
		require.NoError(t, err)
		require.Equal(t, ack, got)
		require.Equal(t, 1, session.SendCallCount(), "the sender distributed the transaction")
	})
	t.Run("refuses a legacy signature over the raw bytes", func(t *testing.T) {
		legacy, err := signer.Sign(rc.genuine)
		require.NoError(t, err)
		ctx, session := newSenderCtx(t, node, legacy)
		_, err = distribute(t, rc.ctx, ctx, session, victimID, rc.genuine)
		require.ErrorContains(t, err, "failed verifying ack signature")
	})
	t.Run("refuses an ack for other bytes", func(t *testing.T) {
		other, err := signer.Sign(ackOf(t, rc.ctx, rc.genuine, []byte("another transaction")))
		require.NoError(t, err)
		ctx, session := newSenderCtx(t, node, other)
		_, err = distribute(t, rc.ctx, ctx, session, victimID, rc.genuine)
		require.ErrorContains(t, err, "failed verifying ack signature")
	})
	t.Run("refuses an ack from another identity", func(t *testing.T) {
		attacker := newOracleNode(t)
		as, err := attacker.sig.GetSigner(attacker.idp.DefaultIdentity())
		require.NoError(t, err)
		forged, err := as.Sign(ackOf(t, rc.ctx, rc.genuine, rc.genuine))
		require.NoError(t, err)
		ctx, session := newSenderCtx(t, node, forged)
		_, err = distribute(t, rc.ctx, ctx, session, victimID, rc.genuine)
		require.ErrorContains(t, err, "failed verifying ack signature")
	})
	t.Run("refuses an empty ack", func(t *testing.T) {
		ctx, session := newSenderCtx(t, node, []byte{})
		_, err := distribute(t, rc.ctx, ctx, session, victimID, rc.genuine)
		require.Error(t, err)
	})
}

// TestEndorseAckIsAcceptedBySender is the EndorseView counterpart of the round trip.
func TestEndorseAckIsAcceptedBySender(t *testing.T) {
	node := newOracleNode(t)
	victimID := node.idp.DefaultIdentity()

	testCtx := newTestEndorseViewContext(t, &TestEndorseViewContextInput{QueueNothing: true})
	base := testCtx.ctx.GetServiceStub
	nip := wrapper.NewNetworkIdentityProvider(node.idp, node.sig)
	testCtx.ctx.GetServiceStub = func(v any) (any, error) {
		if rt, ok := v.(reflect.Type); ok && rt.String() == "*dep.NetworkIdentityProvider" {
			return nip, nil
		}

		return base(v)
	}
	testCtx.ch <- &view.Message{Payload: mustEnvelopeBytes(t, ttx.TypeSignatureRequest, &ttx.SignatureRequest{TX: testCtx.txRaw, Signer: view.Identity("an_issuer")})}
	testCtx.ch <- &view.Message{Payload: mustEnvelopeBytes(t, ttx.TypeTransaction, &ttx.TransactionPayload{Raw: testCtx.txRaw})}
	tx, err := ttx.ReceiveTransaction(testCtx.ctx, ttx.WithTimeout(5*time.Second))
	require.NoError(t, err)
	_, err = ttx.NewEndorseView(tx).Call(testCtx.ctx)
	require.NoError(t, err)
	n := testCtx.session.SendCallCount()
	_, wire := testCtx.session.SendArgsForCall(n - 1)
	sp := &ttx.SignaturePayload{}
	require.NoError(t, json.Unmarshal(mustUnwrapBody(t, wire, ttx.TypeSignature), sp))

	ctx, session := newSenderCtx(t, node, sp.Signature)
	got, err := distribute(t, testCtx.ctx, ctx, session, victimID, testCtx.txRaw)
	require.NoError(t, err)
	require.Equal(t, sp.Signature, got)
}

// TestNonceCapRefusesThePolyglots checks the second layer: with the default cap, the recipient
// refuses both polyglot layouts before the ack.
func TestNonceCapRefusesThePolyglots(t *testing.T) {
	node := newOracleNode(t)
	victimID := node.idp.DefaultIdentity()
	for name, build := range map[string]func(*testing.T, []byte, []byte) []byte{"layout-A": layoutA, "layout-B": layoutB} {
		t.Run(name, func(t *testing.T) {
			rc := newOracleRecipientCtx(t, node)
			poly := build(t, rc.genuine, commandCore(t, victimID, nil, "transfer", []byte(`{"Amount":1000}`)))
			_, err := ttx.NewTransactionFromBytes(rc.ctx, poly)
			require.ErrorContains(t, err, "nonce too long")
			_, err = ttx.NewTransactionFromBytes(rc.ctx, rc.genuine)
			require.NoError(t, err, "an honest transaction is still accepted")
		})
	}
}

// TestAckIsBoundToTheTransaction checks that an ack for one transaction is refused for
// another transaction id or TMS, even when the bytes are the same.
func TestAckIsBoundToTheTransaction(t *testing.T) {
	node := newOracleNode(t)
	victimID := node.idp.DefaultIdentity()
	rc := newOracleRecipientCtx(t, node)
	ack := acceptFlow(t, rc, rc.genuine)
	tx, err := ttx.NewTransactionFromBytes(rc.ctx, rc.genuine)
	require.NoError(t, err)

	for name, tc := range map[string]struct {
		tms  token.TMSID
		txID string
		ok   bool
	}{
		"same":     {tx.TMSID(), tx.ID(), true},
		"other id": {tx.TMSID(), tx.ID() + "x", false},
		"other tms": {token.TMSID{Network: tx.TMSID().Network, Channel: tx.TMSID().Channel, Namespace: tx.TMSID().Namespace + "x"},
			tx.ID(), false},
	} {
		t.Run(name, func(t *testing.T) {
			ctx, session := newSenderCtx(t, node, ack)
			_, err := ttx.DistributeTxToParty(ctx, session, victimID, tc.tms, tc.txID, rc.genuine)
			if tc.ok {
				require.NoError(t, err)
			} else {
				require.ErrorContains(t, err, "failed verifying ack signature")
			}
		})
	}
}
