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
// time a DER TransactionSer and a protobuf FSC viewservicepb.Command. The victim is a real FSC
// node (newOracleNode): the view SDK, its node identity loaded from fsc.identity by FSC's file
// KMS, and the remote view API on gRPC with server TLS (clientAuthRequired false, no
// fsc.view.remote.clients), as a typical deployment enables it. The ack is sent to that view
// service, and the view a test registers as "transfer" must not run. Every refused polyglot must
// be refused by the creator signature check, so a refusal for another reason does not pass a
// test. Bytes that are not a command (TestAckControls' honest ack, the ack's own digest) are
// refused earlier, while FSC parses or validates the header.
//
// TestAckHarnessControl shows that the same harness does run the view when the node signs the
// raw polyglot bytes, so a passing test is not vacuous.
//
// fscnode.New sets the logging of the whole test binary (core.yaml sets logging.spec: error).
//
// Not covered: identities in fsc.view.remote.clients, and FSC's replay guard, which refuses a
// command it has already processed with "command already processed"; every submit here sends
// new bytes.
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
	"fmt"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"strings"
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
	fscnode "github.com/hyperledger-labs/fabric-smart-client/node"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/errors"
	"github.com/hyperledger-labs/fabric-smart-client/platform/view"
	viewsdk "github.com/hyperledger-labs/fabric-smart-client/platform/view/sdk"
	"github.com/hyperledger-labs/fabric-smart-client/platform/view/services/endpoint"
	"github.com/hyperledger-labs/fabric-smart-client/platform/view/services/id"
	"github.com/hyperledger-labs/fabric-smart-client/platform/view/services/metrics/disabled"
	"github.com/hyperledger-labs/fabric-smart-client/platform/view/services/sig"
	"github.com/hyperledger-labs/fabric-smart-client/platform/view/services/viewservice"
	protos "github.com/hyperledger-labs/fabric-smart-client/platform/view/services/viewservice/viewservicepb"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// ---------------------------------------------------------------------------------------------
// The victim's FSC node: a real node with the view SDK, its view service on gRPC over TLS.

type oracleNode struct {
	idp     *id.Service
	sig     *sig.Service
	reg     *viewservice.Registry
	certPEM []byte
	addr    string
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
		IPAddresses:  []net.IP{net.ParseIP("127.0.0.1"), net.IPv6loopback},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	require.NoError(t, err)
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyDER, err := x509.MarshalPKCS8PrivateKey(key)
	require.NoError(t, err)
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER})

	return certPEM, keyPEM
}

// oracleCoreYAML configures a node that enables the remote view API on gRPC with server TLS,
// clientAuthRequired false and no fsc.view.remote.clients. The node certificate is its
// identity and its TLS certificate. clientRootCAs, if set, makes the server verify a client
// certificate when one is given.
const oracleCoreYAML = `---
logging:
  spec: error
fsc:
  id: oracle-node
  identity:
    cert:
      file: %[1]q
    key:
      file: %[2]q
  view:
    remote:
      enabled: true
      backends: [grpc]
  tls:
    enabled: true
    cert:
      file: %[1]q
    key:
      file: %[2]q
    clientAuthRequired: false
%[3]s  grpc:
    enabled: true
    address: 127.0.0.1:0
  shutdown:
    drainTimeout: 1s
    teardownTimeout: 5s
  p2p:
    type: websocket
    listenAddress: /ip4/127.0.0.1/tcp/0
    opts: {}
  web:
    enabled: false
  tracing:
    provider: none
  metrics:
    provider: none
`

// newOracleNode starts a real FSC node with the view SDK. Its gRPC view service trusts the
// client certificates in clientRootCAs, if a client presents one.
func newOracleNode(t *testing.T, clientRootCAs ...[]byte) *oracleNode {
	t.Helper()
	certPEM, keyPEM := oracleNewECDSAKeyPair(t)
	dir := t.TempDir()
	certFile, keyFile := filepath.Join(dir, "cert.pem"), filepath.Join(dir, "key.pem")
	require.NoError(t, os.WriteFile(certFile, certPEM, 0o600))
	require.NoError(t, os.WriteFile(keyFile, keyPEM, 0o600))
	var cas strings.Builder
	if len(clientRootCAs) > 0 {
		cas.WriteString("    clientRootCAs:\n      files:\n")
		for i, ca := range clientRootCAs {
			f := filepath.Join(dir, fmt.Sprintf("client-ca-%d.pem", i))
			require.NoError(t, os.WriteFile(f, ca, 0o600))
			fmt.Fprintf(&cas, "      - %q\n", f)
		}
	}
	require.NoError(t, os.WriteFile(filepath.Join(dir, "core.yaml"), fmt.Appendf(nil, oracleCoreYAML, certFile, keyFile, cas.String()), 0o600))

	n, err := fscnode.New(dir)
	require.NoError(t, err)
	sdk := viewsdk.Compose(n, &viewsdk.Module{})
	require.NoError(t, n.InstallSDK(sdk))
	// FSC's Node.Start says to call Stop after an error, to release what started
	t.Cleanup(func() { require.NoError(t, n.Stop(context.Background())) })
	require.NoError(t, n.Start(t.Context()))

	var addr string
	require.NoError(t, sdk.Container().Invoke(func(s viewsdk.GRPCServer) {
		if a, ok := s.(interface{ Address() string }); ok {
			addr = a.Address()
		}
	}))
	require.NotEmpty(t, addr, "the gRPC server reports its address")
	idp, err := id.GetService(n)
	require.NoError(t, err)
	sigService, err := sig.GetService(n)
	require.NoError(t, err)
	reg, err := viewservice.GetRegistry(n)
	require.NoError(t, err)

	return &oracleNode{idp: idp, sig: sigService, reg: reg, certPEM: certPEM, addr: addr}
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
// The victim's FSC view service: the node's own gRPC view service, with a factory "transfer"
// standing in for the application's transfer view.

// oracleViewRecorder records the runs of the "transfer" view. The view runs on a server
// goroutine, so every field is read and written under mu.
type oracleViewRecorder struct {
	mu    sync.Mutex
	runs  int
	input []byte
	me    view.Identity
}

// Runs returns how often the view ran.
func (r *oracleViewRecorder) Runs() int {
	r.mu.Lock()
	defer r.mu.Unlock()

	return r.runs
}

// Ran returns the input and the identity of the last run.
func (r *oracleViewRecorder) Ran() ([]byte, view.Identity) {
	r.mu.Lock()
	defer r.mu.Unlock()

	return r.input, r.me
}

type oracleTransferFactory struct{ rec *oracleViewRecorder }

func (f oracleTransferFactory) NewView(in []byte) (view.View, error) {
	return oracleTransferView{rec: f.rec, in: in}, nil
}

type oracleTransferView struct {
	rec *oracleViewRecorder
	in  []byte
}

func (v oracleTransferView) Call(ctx view.Context) (any, error) {
	v.rec.mu.Lock()
	defer v.rec.mu.Unlock()
	v.rec.runs++
	v.rec.input = append([]byte(nil), v.in...)
	v.rec.me = ctx.Me()

	return []byte("EXECUTED:" + string(v.in)), nil
}

// newOracleViewService registers a fresh recorder as the node's "transfer" view, replacing the
// one before, and returns it.
func newOracleViewService(t *testing.T, node *oracleNode) *oracleViewRecorder {
	t.Helper()
	rec := &oracleViewRecorder{}
	require.NoError(t, node.reg.RegisterFactory("transfer", oracleTransferFactory{rec: rec}))

	return rec
}

// submit sends sc to the node's view service over TLS, trusting only the node's certificate.
// clientCert, if given, is presented as the client certificate.
func submit(t *testing.T, node *oracleNode, sc *protos.SignedCommand, clientCert ...tls.Certificate) *protos.CommandResponse {
	t.Helper()
	roots := x509.NewCertPool()
	require.True(t, roots.AppendCertsFromPEM(node.certPEM))
	conn, err := grpc.NewClient(node.addr, grpc.WithTransportCredentials(credentials.NewTLS(&tls.Config{
		RootCAs:      roots,
		Certificates: clientCert,
		MinVersion:   tls.VersionTLS12,
	})))
	require.NoError(t, err)
	defer func() { require.NoError(t, conn.Close()) }()
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	resp, err := protos.NewViewServiceClient(conn).ProcessCommand(ctx, sc)
	require.NoError(t, err)

	return decodeResponse(t, resp)
}

// requireRefused checks that the view service's access control refused cr because the creator
// signature did not verify, and that the view did not run.
func requireRefused(t *testing.T, cr *protos.CommandResponse, rec *oracleViewRecorder) {
	t.Helper()
	require.Contains(t, cr.GetErr().GetMessage(), "failed verifying signature from")
	require.Contains(t, cr.GetErr().GetMessage(), "signature not valid")
	require.Zero(t, rec.Runs(), "the view service must not run a view on the strength of a ttx ack")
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

// oracleLayouts are the two polyglot layouts.
var oracleLayouts = []struct {
	name  string
	build func(*testing.T, []byte, []byte) []byte
}{{"layout-A", layoutA}, {"layout-B", layoutB}}

func TestAcceptAckIsNotAnFSCCommandSignature(t *testing.T) {
	for _, layout := range oracleLayouts {
		t.Run(layout.name, func(t *testing.T) {
			// the attacker's own client TLS certificate, used only in the mTLS case; the node
			// trusts it as a client root CA, so the server verifies it when it is presented
			attackerTLSPEM, attackerTLSKey := oracleNewECDSAKeyPair(t)
			attackerTLS, err := tls.X509KeyPair(attackerTLSPEM, attackerTLSKey)
			require.NoError(t, err)
			attackerTLSHash := sha256.Sum256(attackerTLS.Certificate[0])

			node := newOracleNode(t, attackerTLSPEM)
			victimID := node.idp.DefaultIdentity()
			t.Logf("victim node identity: %d bytes, equal to the PEM file: %v", len(victimID), string(victimID) == string(node.certPEM))

			cases := []struct {
				name       string
				tlsHash    []byte
				clientCert []tls.Certificate
			}{
				{"server-TLS-no-client-cert", nil, nil},
				{"mTLS-attacker-cert-verified(clientRootCAs)", attackerTLSHash[:], []tls.Certificate{attackerTLS}},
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
					cmd := &protos.Command{}
					require.NoError(t, proto.Unmarshal(poly, cmd), "FSC proto.Unmarshal must accept the polyglot")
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

					// (4) the victim node's view service, over gRPC and TLS. With a client
					// certificate, first show that the server verified it: a command that does
					// not name it is refused by the TLS binding, before the signature check.
					if c.clientCert != nil {
						unbound := commandCore(t, victimID, nil, "transfer", viewInput)
						cr := submit(t, node, &protos.SignedCommand{Command: unbound, Signature: ack}, c.clientCert...)
						require.Contains(t, cr.GetErr().GetMessage(), "does not name the client TLS certificate")
					}
					rec := newOracleViewService(t, node)
					cr := submit(t, node, &protos.SignedCommand{Command: poly, Signature: ack}, c.clientCert...)
					t.Logf("ProcessCommand: err=%q result=%q runs=%d", cr.GetErr().GetMessage(), cr.GetCallViewResponse().GetResult(), rec.Runs())

					// correct behaviour: a payment acknowledgement must not authorize a view call
					requireRefused(t, cr, rec)
				})
			}
		})
	}
}

// Controls: the ack of an honest transaction is not usable, and the view service does enforce
// the creator signature (a polyglot that another key signed is refused).
func TestAckControls(t *testing.T) {
	node := newOracleNode(t)
	victimID := node.idp.DefaultIdentity()

	// honest bytes, honest ack: the bytes are not a command, so the view service refuses them
	// before it checks the signature
	rc := newOracleRecipientCtx(t, node)
	ack := acceptFlow(t, rc, rc.genuine)
	rec := newOracleViewService(t, node)
	cr := submit(t, node, &protos.SignedCommand{Command: rc.genuine, Signature: ack})
	t.Logf("honest ack submitted as command: %s", cr.GetErr().GetMessage())
	require.NotEmpty(t, cr.GetErr().GetMessage())
	require.Zero(t, rec.Runs())

	// polyglot with the victim as creator but signed by another key
	rc2 := newOracleRecipientCtx(t, node)
	poly := layoutB(t, rc2.genuine, commandCore(t, victimID, nil, "transfer", nil))
	_, otherKey := oracleNewECDSAKeyPair(t)
	signer, err := sig.NewSigner(otherKey)
	require.NoError(t, err)
	forged, err := signer.Sign(poly)
	require.NoError(t, err)
	cr = submit(t, node, &protos.SignedCommand{Command: poly, Signature: forged})
	t.Logf("polyglot signed by another key: %s", cr.GetErr().GetMessage())
	requireRefused(t, cr, rec)
}

// endorseGenuine returns the transaction that the endorse test context encodes.
func endorseGenuine(t *testing.T) []byte {
	t.Helper()

	return newTestEndorseViewContext(t, &TestEndorseViewContextInput{QueueNothing: true}).txRaw
}

// endorseFlow runs EndorseView for the victim as a required signer (here an issuer the request
// names) on the polyglot that build makes from the endorse test transaction and core, and
// returns the polyglot and the ack. The attacker's SignatureRequest and the distributed
// transaction both carry the polyglot, so validateEndorsedTransaction (same nonce, creator,
// request) passes and EndorseView.ack signs it.
func endorseFlow(t *testing.T, node *oracleNode, build func(*testing.T, []byte, []byte) []byte, core []byte) ([]byte, []byte) {
	t.Helper()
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
	poly := build(t, testCtx.txRaw, core)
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

	return poly, sp.Signature
}

// EndorseView variant of TestAcceptAckIsNotAnFSCCommandSignature. The endorse test transaction
// is too short for layout A, so it uses layout B.
func TestEndorseAckIsNotAnFSCCommandSignature(t *testing.T) {
	node := newOracleNode(t)
	victimID := node.idp.DefaultIdentity()
	viewInput := []byte(`{"Amount":1000,"Recipient":"mallory"}`)
	poly, ack := endorseFlow(t, node, layoutB, commandCore(t, victimID, nil, "transfer", viewInput))
	rec := newOracleViewService(t, node)
	cr := submit(t, node, &protos.SignedCommand{Command: poly, Signature: ack})
	t.Logf("ProcessCommand: err=%q result=%q runs=%d", cr.GetErr().GetMessage(), cr.GetCallViewResponse().GetResult(), rec.Runs())
	requireRefused(t, cr, rec)
}

// TestAckHarnessControl shows that the harness above is able to detect the bug: for each layout
// and ack kind, when the node signs the raw polyglot bytes, as the ack did before the fix, the
// view service runs the attacker's view as the node. The ack itself no longer does that.
func TestAckHarnessControl(t *testing.T) {
	node := newOracleNode(t)
	victimID := node.idp.DefaultIdentity()
	signer, err := node.sig.GetSigner(victimID)
	require.NoError(t, err)
	core := func(t *testing.T) []byte {
		t.Helper()

		return commandCore(t, victimID, nil, "transfer", []byte(`{"Amount":1000}`))
	}
	// Layout A needs at least 253 bytes after the nonce; the endorse test transaction has fewer,
	// so the endorse ack is checked with layout B only.
	kinds := []struct {
		name    string
		layoutA bool
		genuine func(*testing.T) []byte
		ack     func(*testing.T, func(*testing.T, []byte, []byte) []byte) ([]byte, []byte)
	}{
		{"accept", true, func(t *testing.T) []byte {
			t.Helper()

			return newOracleRecipientCtx(t, node).genuine
		}, func(t *testing.T, build func(*testing.T, []byte, []byte) []byte) ([]byte, []byte) {
			t.Helper()
			rc := newOracleRecipientCtx(t, node)
			poly := build(t, rc.genuine, core(t))

			return poly, acceptFlow(t, rc, poly)
		}},
		{"endorse", false, endorseGenuine, func(t *testing.T, build func(*testing.T, []byte, []byte) []byte) ([]byte, []byte) {
			t.Helper()

			return endorseFlow(t, node, build, core(t))
		}},
	}
	for _, layout := range oracleLayouts {
		for _, kind := range kinds {
			if layout.name == "layout-A" && !kind.layoutA {
				continue
			}
			t.Run(layout.name+"/"+kind.name, func(t *testing.T) {
				poly := layout.build(t, kind.genuine(t), core(t))
				legacy, err := signer.Sign(poly) // what the ack signed before the fix
				require.NoError(t, err)
				rec := newOracleViewService(t, node)
				cr := submit(t, node, &protos.SignedCommand{Command: poly, Signature: legacy})
				require.Empty(t, cr.GetErr().GetMessage())
				require.Equal(t, 1, rec.Runs(), "a raw signature over the polyglot runs the view: the harness can see the bug")
				_, me := rec.Ran()
				require.True(t, me.Equal(victimID), "the view ran as the node")

				// the real ack over the same kind of bytes does not
				poly2, ack := kind.ack(t, layout.build)
				rec2 := newOracleViewService(t, node)
				requireRefused(t, submit(t, node, &protos.SignedCommand{Command: poly2, Signature: ack}), rec2)
			})
		}
	}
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
	rec := newOracleViewService(t, node)
	cr := submit(t, node, &protos.SignedCommand{Command: digest, Signature: ack})
	t.Logf("digest submitted as command: %s", cr.GetErr().GetMessage())
	require.NotEmpty(t, cr.GetErr().GetMessage(), "the signed digest must be refused as a command")
	require.Zero(t, rec.Runs())

	// and for many inputs, the digest never carries a command header with a creator
	for i := range 2000 {
		d := ttx.AckMessage(token.TMSID{Network: "n", Namespace: "ns"}, "tx", randBytes(t, 1+i%97))
		cmd := &protos.Command{}
		if err := proto.Unmarshal(d, cmd); err == nil {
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
		_, otherKey := oracleNewECDSAKeyPair(t)
		as, err := sig.NewSigner(otherKey)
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
