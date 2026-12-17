/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package tcc_test

// Regression test for read-only query response amplification. A query that repeats one key up to the item cap used to
// make the chaincode build a response larger than the 100 MiB gRPC limit of the shim. The shim then
// failed the send and, in classic launch mode, tcc/main panicked.
//
// TestChaincodeBinary_OversizedQuery builds the real chaincode binary (./main) and runs it,
// unmodified, in both Fabric deployment modes against a fake peer on 127.0.0.1 that speaks the
// chaincode protocol: classic mode (the peer launches the chaincode, which dials the peer) and
// chaincode-as-a-service mode (the chaincode listens, the peer dials it). It sends the attack
// query, then an ordinary one on the same stream. The attack must get an error response and the
// ordinary query must be answered. Cases come from TCC_BIN_CASES ("fn:value:repeats,...").
//
// Values: "pp" is the zkatdlog public-parameter blob stored under the setup key (any caller can
// name that key; no write is needed). "fat" is a fabtoken output whose owner is a 262,035-byte
// blob, the largest the fabtoken validator accepts under the default limits.

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/LFDT-Panurus/panurus/token/core/fabtoken/v1/actions"
	"github.com/LFDT-Panurus/panurus/token/services/identity"
	"github.com/LFDT-Panurus/panurus/token/services/identity/x509"
	"github.com/LFDT-Panurus/panurus/token/services/network/common/rws/keys"
	"github.com/LFDT-Panurus/panurus/token/services/network/fabric/tcc"
	token2 "github.com/LFDT-Panurus/panurus/token/token"
	pb "github.com/hyperledger/fabric-protos-go-apiv2/peer"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/protobuf/proto"
)

const (
	mib = 1 << 20
	// binFatOwnerBytes is the largest owner blob the real fabtoken validator accepts in a transfer
	// output under DefaultResourceLimits (measured by TestPoC_FatOwnerOutputAccepted).
	binFatOwnerBytes = 262035
	// binShimMaxMsg is the fabric-chaincode-go v2 shim's gRPC send and receive limit (100 MiB).
	binShimMaxMsg = 100 * mib
)

// binAttackerOutput is the ledger value the translator stores under the attacker's output key
// (storeOutput writes Output.Serialize()).
func binAttackerOutput(tb testing.TB) []byte {
	tb.Helper()
	owner, err := identity.WrapWithType(x509.IdentityType, bytes.Repeat([]byte{'A'}, binFatOwnerBytes))
	require.NoError(tb, err)
	raw, err := (&actions.Output{Owner: owner, Type: "USD", Quantity: "0x1"}).Serialize()
	require.NoError(tb, err)

	return raw
}

// binPublicParams returns a real zkatdlog public-parameter blob (64-bit, BLS12-381, from the
// repository's regression test data): the value stored under the setup key.
func binPublicParams(tb testing.TB) []byte {
	tb.Helper()
	raw, err := os.ReadFile("../../../../core/zkatdlog/nogh/v1/regression/testdata/zero/64-BLS12_381_BBS_GURVY/pp.json")
	require.NoError(tb, err)
	var f struct {
		PP string `json:"pp"`
	}
	require.NoError(tb, json.Unmarshal(raw, &f))
	pp, err := base64.StdEncoding.DecodeString(f.PP)
	require.NoError(tb, err)

	return pp
}

type binCase struct {
	fn    string // queryStates | queryTokens
	value string // pp | fat
	n     int    // how many times the request repeats the same key
}

func (c binCase) String() string { return fmt.Sprintf("%s:%s:%d", c.fn, c.value, c.n) }

func binParseCases(tb testing.TB, env, def string) []binCase {
	tb.Helper()
	spec := os.Getenv(env)
	if spec == "" {
		spec = def
	}
	var out []binCase
	for _, c := range strings.Split(spec, ",") {
		p := strings.Split(c, ":")
		require.Len(tb, p, 3, "case %q", c)
		n, err := strconv.Atoi(p[2])
		require.NoError(tb, err)
		out = append(out, binCase{fn: p[0], value: p[1], n: n})
	}

	return out
}

// binArg builds the attacker's query argument: the same key (or token id) repeated c.n times.
func binArg(tb testing.TB, c binCase) []byte {
	tb.Helper()
	kt := &keys.Translator{}
	var arg []byte
	var err error
	switch c.fn {
	case tcc.QueryStates:
		var key string
		if c.value == "pp" {
			key, err = kt.CreateSetupKey()
		} else {
			key, err = kt.CreateOutputKey("attacker-tx", 0)
		}
		require.NoError(tb, err)
		ks := make([]string, c.n)
		for i := range ks {
			ks[i] = key
		}
		arg, err = json.Marshal(ks)
	case tcc.QueryTokensFunctions:
		require.Equal(tb, "fat", c.value, "queryTokens only names output keys")
		ids := make([]*token2.ID, c.n)
		for i := range ids {
			ids[i] = &token2.ID{TxId: "attacker-tx", Index: 0}
		}
		arg, err = json.Marshal(ids)
	default:
		tb.Fatalf("unknown fn %s", c.fn)
	}
	require.NoError(tb, err)

	return arg
}

func binValue(tb testing.TB, which string) []byte {
	tb.Helper()
	if which == "pp" {
		return binPublicParams(tb)
	}

	return binAttackerOutput(tb)
}

// ---------------------------------------------------------------------------------------------
// The real chaincode binary against a fake peer on 127.0.0.1.

type binLog struct {
	mu      sync.Mutex
	lines   []string
	results []*pb.Response // the COMPLETED responses, in order
}

func (l *binLog) result(i int) *pb.Response {
	l.mu.Lock()
	defer l.mu.Unlock()
	if i >= len(l.results) {
		return nil
	}

	return l.results[i]
}

func (l *binLog) logf(format string, args ...any) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.lines = append(l.lines, fmt.Sprintf(format, args...))
}

func (l *binLog) dump(t *testing.T, prefix string) {
	t.Helper()
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, s := range l.lines {
		t.Logf("%s %s", prefix, s)
	}
	l.lines = nil
}

type binStream interface {
	Send(*pb.ChaincodeMessage) error
	Recv() (*pb.ChaincodeMessage, error)
}

// binPeerSession plays the peer's side of one chaincode stream, as Fabric does: it answers the
// chaincode's REGISTER with REGISTERED and READY, sends each transaction in turn and answers every
// GET_STATE with value. It returns how many transactions were answered (COMPLETED or ERROR).
func binPeerSession(stream binStream, fn string, value []byte, txs [][]byte, log *binLog) int {
	msg, err := stream.Recv()
	if err != nil {
		log.logf("peer: no REGISTER: %v", err)

		return 0
	}
	log.logf("peer: got %s", msg.Type)
	if stream.Send(&pb.ChaincodeMessage{Type: pb.ChaincodeMessage_REGISTERED}) != nil ||
		stream.Send(&pb.ChaincodeMessage{Type: pb.ChaincodeMessage_READY}) != nil {
		log.logf("peer: registration failed")

		return 0
	}
	for i, arg := range txs {
		txid := fmt.Sprintf("tx-%d", i)
		input, _ := proto.Marshal(&pb.ChaincodeInput{Args: [][]byte{[]byte(fn), arg}})
		if err := stream.Send(&pb.ChaincodeMessage{Type: pb.ChaincodeMessage_TRANSACTION, Txid: txid, ChannelId: "ch", Payload: input}); err != nil {
			log.logf("peer: %s: send failed: %v", txid, err)

			return i
		}
		gets, start := 0, time.Now()
		for answered := false; !answered; {
			m, err := stream.Recv()
			if err != nil {
				log.logf("peer: %s (%s, %d B request): stream ended after %d GET_STATE in %v: %v",
					txid, fn, len(arg), gets, time.Since(start).Round(time.Millisecond), err)

				return i
			}
			switch m.Type {
			case pb.ChaincodeMessage_GET_STATE:
				gets++
				if err := stream.Send(&pb.ChaincodeMessage{Type: pb.ChaincodeMessage_RESPONSE, Txid: m.Txid, ChannelId: m.ChannelId, Payload: value}); err != nil {
					log.logf("peer: %s: send RESPONSE failed: %v", txid, err)

					return i
				}
			case pb.ChaincodeMessage_COMPLETED:
				r := &pb.Response{}
				_ = proto.Unmarshal(m.Payload, r)
				log.mu.Lock()
				log.results = append(log.results, r)
				log.mu.Unlock()
				log.logf("peer: %s (%s, %d B request): COMPLETED status=%d payload=%d B after %d GET_STATE in %v",
					txid, fn, len(arg), r.Status, len(r.Payload), gets, time.Since(start).Round(time.Millisecond))
				answered = true
			case pb.ChaincodeMessage_ERROR:
				log.logf("peer: %s: ERROR %s", txid, m.Payload)
				answered = true
			default:
				log.logf("peer: %s: unexpected %s", txid, m.Type)
			}
		}
	}

	return len(txs)
}

// binPeerServer is the peer's chaincode listener in classic mode (ChaincodeSupport.Register).
type binPeerServer struct {
	pb.UnimplementedChaincodeSupportServer
	fn       string
	value    []byte
	txs      [][]byte
	log      *binLog
	answered atomic.Int64
}

func (p *binPeerServer) Register(stream pb.ChaincodeSupport_RegisterServer) error {
	p.answered.Store(int64(binPeerSession(stream, p.fn, p.value, p.txs, p.log)))

	return nil
}

func binBuildChaincode(t *testing.T) string {
	t.Helper()
	goBin, err := exec.LookPath("go")
	if err != nil {
		t.Skip("go toolchain not in PATH")
	}
	bin := filepath.Join(t.TempDir(), "tcc")
	out, err := exec.Command(goBin, "build", "-o", bin, "./main").CombinedOutput()
	require.NoError(t, err, "go build ./main: %s", out)

	return bin
}

// binEnv is the test's environment without any chaincode or peer settings, plus extra.
func binEnv(extra ...string) []string {
	var env []string
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, "CHAINCODE_") && !strings.HasPrefix(kv, "CORE_") {
			env = append(env, kv)
		}
	}

	return append(env, extra...)
}

type binProc struct {
	cmd    *exec.Cmd
	out    *bytes.Buffer
	exited chan struct{}
	err    error
}

func binStart(t *testing.T, bin string, args, env []string) *binProc {
	t.Helper()
	p := &binProc{cmd: exec.Command(bin, args...), out: &bytes.Buffer{}, exited: make(chan struct{})}
	p.cmd.Env = env
	p.cmd.Stdout, p.cmd.Stderr = p.out, p.out
	require.NoError(t, p.cmd.Start())
	go func() { p.err = p.cmd.Wait(); close(p.exited) }()

	return p
}

func (p *binProc) alive() bool {
	select {
	case <-p.exited:
		return false
	default:
		return true
	}
}

// report waits for the process and logs its exit status, peak RSS and panic line, if any.
func (p *binProc) report(t *testing.T, prefix string, timeout time.Duration) {
	t.Helper()
	select {
	case <-p.exited:
	case <-time.After(timeout):
		_ = p.cmd.Process.Kill() // only the process this test started
		<-p.exited
	}
	maxRSS := int64(0)
	if ru, ok := p.cmd.ProcessState.SysUsage().(*syscall.Rusage); ok {
		maxRSS = ru.Maxrss // KiB on Linux, bytes on macOS
		if runtime.GOOS == "darwin" {
			maxRSS /= 1024
		}
	}
	t.Logf("%s chaincode process: exit=%v, peak RSS %.1f MiB", prefix, p.err, float64(maxRSS)/1024)
	for _, l := range strings.Split(p.out.String(), "\n") {
		if strings.HasPrefix(l, "panic:") {
			t.Logf("%s chaincode stderr: %s", prefix, l)
		}
	}
}

// requireAttackRejected checks that the attack query got the typed budget error, not a response.
func requireAttackRejected(t *testing.T, r *pb.Response) {
	t.Helper()
	require.NotNil(t, r, "the attack query got no response")
	require.EqualValues(t, 500, r.Status)
	require.Contains(t, r.Message, tcc.ErrQueryResponseTooLarge.Error())
	require.Empty(t, r.Payload)
}

func TestChaincodeBinary_OversizedQuery(t *testing.T) {
	if testing.Short() {
		t.Skip("builds and runs the chaincode binary")
	}
	bin := binBuildChaincode(t)
	for _, c := range binParseCases(t, "TCC_BIN_CASES", "queryStates:pp:4096,queryTokens:fat:256") {
		value := binValue(t, c.value)
		attack := binArg(t, c)
		followUp := binArg(t, binCase{fn: c.fn, value: c.value, n: 1})

		// Classic mode: tcc/main calls shim.Start, which dials the peer.
		t.Run(c.String()+"/classic", func(t *testing.T) {
			lis, err := net.Listen("tcp", "127.0.0.1:0")
			require.NoError(t, err)
			// the Fabric peer's chaincode listener uses the same 100 MiB limits
			srv := grpc.NewServer(grpc.MaxRecvMsgSize(binShimMaxMsg), grpc.MaxSendMsgSize(binShimMaxMsg))
			log := &binLog{}
			peer := &binPeerServer{fn: c.fn, value: value, txs: [][]byte{attack, followUp}, log: log}
			pb.RegisterChaincodeSupportServer(srv, peer)
			go func() { _ = srv.Serve(lis) }()
			defer srv.Stop()

			p := binStart(t, bin, []string{"-peer.address=" + lis.Addr().String()},
				binEnv("CORE_CHAINCODE_ID_NAME=tcc:1.0", "CORE_PEER_TLS_ENABLED=false"))
			p.report(t, "[classic]", 10*time.Minute)
			time.Sleep(100 * time.Millisecond)
			log.dump(t, "[classic]")

			// Correct behaviour: the chaincode answers the attack query (or rejects it) and stays
			// connected, so the ordinary one-key query that follows on the same stream is answered.
			require.EqualValues(t, 2, peer.answered.Load(), "the attack query ended the chaincode's stream (and process) before the follow-up query was answered")
			requireAttackRejected(t, log.result(0))
			require.EqualValues(t, 200, log.result(1).GetStatus(), "the ordinary query after the attack must succeed")
		})

		// Chaincode-as-a-service: tcc/main runs shim.ChaincodeServer; the peer dials it.
		t.Run(c.String()+"/ccaas", func(t *testing.T) {
			l, err := net.Listen("tcp", "127.0.0.1:0")
			require.NoError(t, err)
			addr := l.Addr().String()
			require.NoError(t, l.Close())
			p := binStart(t, bin, nil,
				binEnv("CHAINCODE_ID=tcc:1.0", "CHAINCODE_SERVER_ADDRESS="+addr, "CHAINCODE_TLS=false"))
			defer func() { _ = p.cmd.Process.Kill() }() // only the process this test started

			conn, err := grpc.NewClient(addr, grpc.WithTransportCredentials(insecure.NewCredentials()),
				grpc.WithDefaultCallOptions(grpc.MaxCallRecvMsgSize(binShimMaxMsg), grpc.MaxCallSendMsgSize(binShimMaxMsg)))
			require.NoError(t, err)
			defer func() { _ = conn.Close() }()
			session := func(txs [][]byte, log *binLog, timeout time.Duration) int {
				ctx, cancel := context.WithTimeout(context.Background(), timeout)
				defer cancel()
				stream, err := pb.NewChaincodeClient(conn).Connect(ctx, grpc.WaitForReady(true))
				if err != nil {
					log.logf("peer: connect failed: %v", err)

					return 0
				}
				defer func() { _ = stream.CloseSend() }()

				return binPeerSession(stream, c.fn, value, txs, log)
			}

			log := &binLog{}
			first := session([][]byte{attack, followUp}, log, 10*time.Minute)
			time.Sleep(500 * time.Millisecond)
			alive := p.alive()
			log.logf("after the attack stream: chaincode process alive=%v", alive)
			if alive {
				second := session([][]byte{followUp}, log, 30*time.Second)
				log.logf("new stream: %d of 1 transactions answered; chaincode process alive=%v", second, p.alive())
			}
			stillRunning := p.alive()
			_ = p.cmd.Process.Kill() // end of the test: stop the chaincode server this test started
			p.report(t, fmt.Sprintf("[ccaas] (still running when the test stopped it: %v)", stillRunning), 10*time.Second)
			log.dump(t, "[ccaas]")

			// Correct behaviour: as in classic mode, the follow-up query on the same stream is answered.
			require.Equal(t, 2, first, "the attack query ended the chaincode's stream before the follow-up query was answered")
			requireAttackRejected(t, log.result(0))
			require.EqualValues(t, 200, log.result(1).GetStatus(), "the ordinary query after the attack must succeed")
		})
	}
}
