/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package fungible

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	token3 "github.com/LFDT-Panurus/panurus/integration/token"
	"github.com/LFDT-Panurus/panurus/integration/token/fungible/views"
	"github.com/hyperledger-labs/fabric-smart-client/integration"
	"github.com/hyperledger-labs/fabric-smart-client/integration/nwo/common"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/errors"
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

const (
	// queryAmpRepeats is MaxQueryItems of the token chaincode: the most a request may name.
	queryAmpRepeats = 4096
	// queryAmpShimLimit is the gRPC message limit of the chaincode shim.
	queryAmpShimLimit = 100 << 20
	// queryAmpRejected is the error of the token chaincode for a response over its budget.
	queryAmpRejected = "query response exceeds maximum allowed size"
	// queryAmpCrash is what tcc/main prints when the shim ends its stream (classic launch mode).
	queryAmpCrash = "panic: cannot start chaincode"

	queryAmpBaseline  = 10 * time.Second
	queryAmpAttack    = 25 * time.Second
	queryAmpAttackers = 2
)

var commitRegexp = regexp.MustCompile(`Committed block \[(\d+)\] with (\d+) transaction\(s\) in (\d+)ms`)

// queryAmpCounters tallies the outcome of one loop of operations.
type queryAmpCounters struct {
	mu        sync.Mutex
	ok, fail  int
	failures  []string
	latencies []time.Duration
}

func (c *queryAmpCounters) record(d time.Duration, err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if err != nil {
		c.fail++
		if len(c.failures) < 5 {
			c.failures = append(c.failures, err.Error())
		}

		return
	}
	c.ok++
	c.latencies = append(c.latencies, d)
}

func (c *queryAmpCounters) String() string {
	c.mu.Lock()
	defer c.mu.Unlock()

	return fmt.Sprintf("ok=%d fail=%d max=%v", c.ok, c.fail, maxDuration(c.latencies))
}

func maxDuration(ds []time.Duration) time.Duration {
	var m time.Duration
	for _, d := range ds {
		m = max(m, d)
	}

	return m.Round(time.Millisecond)
}

// peerLogs returns the logs of the Fabric peers of the network (see common.Opts.LogPeersToFile).
func peerLogs(network *integration.Infrastructure) []string {
	var logs []string
	_ = filepath.WalkDir(network.TestDir, func(path string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() && strings.HasSuffix(path, ".log") &&
			strings.Contains(path, string(filepath.Separator)+"logs"+string(filepath.Separator)) &&
			!strings.Contains(strings.ToLower(path), "orderer") {
			logs = append(logs, path)
		}

		return nil
	})

	return logs
}

// logOffsets returns the current size of every peer log.
func logOffsets(logs []string) map[string]int64 {
	offsets := map[string]int64{}
	for _, l := range logs {
		if fi, err := os.Stat(l); err == nil {
			offsets[l] = fi.Size()
		}
	}

	return offsets
}

// logsSince returns what the peers logged after offsets.
func logsSince(offsets map[string]int64) string {
	var sb strings.Builder
	for l, off := range offsets {
		raw, err := os.ReadFile(l)
		if err != nil || int64(len(raw)) < off {
			continue
		}
		sb.Write(raw[off:])
	}

	return sb.String()
}

// commitTimes returns the commit time in ms of every block committed in the logs.
func commitTimes(logs string) []int {
	var out []int
	for _, m := range commitRegexp.FindAllStringSubmatch(logs, -1) {
		if v, err := strconv.Atoi(m[3]); err == nil {
			out = append(out, v)
		}
	}

	return out
}

func maxInt(vs []int) int {
	m := 0
	for _, v := range vs {
		m = max(m, v)
	}

	return m
}

func tccQuery(network *integration.Infrastructure, node *token3.NodeReference, q *views.TCCQuery) (*views.TCCQueryResult, error) {
	raw, err := network.Client(node.ReplicaName()).CallView(context.Background(), "TCCQuery", common.JSONMarshall(q))
	if err != nil {
		return nil, err
	}
	res := &views.TCCQueryResult{}
	common.JSONUnmarshal(raw.([]byte), res)

	return res, nil
}

// TestQueryAmplification verifies that repeating a key in a read-only chaincode query does not amplify response size or disrupt the peer.
//
// alice, an ordinary member of the channel, sends queryStates naming the setup key (where the
// public parameters are stored) 4096 times. On a network with 64-bit parameters the response of
// an unbounded token chaincode is larger than the 100 MiB message limit of the shim: the shim
// fails the send and tcc/main panics. The peer holds its state-database read lock for the whole
// simulation, so a block commit waits for the query. Meanwhile the issuer issues to bob, bob
// transfers to charlie, and charlie reads the public parameters.
//
// The spec asserts the fixed behaviour: every attack query is answered with the budget error, the
// chaincode never crashes, and no honest operation fails. On a build without the fix it fails on
// the first of these.
//
// The network must be started with 64-bit public parameters and with common.Opts.LogPeersToFile.
func TestQueryAmplification(network *integration.Infrastructure, sel *token3.ReplicaSelector) {
	auditor := sel.Get("auditor")
	issuer := sel.Get("issuer")
	alice := sel.Get("alice")
	bob := sel.Get("bob")
	charlie := sel.Get("charlie")
	RegisterAuditor(network, auditor)

	// give some time to the nodes to get the public parameters
	time.Sleep(10 * time.Second)
	SetKVSEntry(network, issuer, "auditor", auditor.Id())
	CheckPublicParams(network, issuer, auditor, alice, bob, charlie)

	// Precondition: the network is the one of the advisory. A single read of the setup key is
	// large enough that 4096 of them cross the shim's limit, so an unbounded chaincode cannot
	// answer the attack.
	probe, err := tccQuery(network, alice, &views.TCCQuery{Function: "queryStates", SetupKeyRepeats: 1})
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	gomega.Expect(probe.Error).To(gomega.BeEmpty(), "alice cannot read the setup key")
	ginkgo.GinkgoWriter.Printf("PROBE alice queryStates(setup key x1): request=%dB response=%dB\n", probe.RequestBytes, probe.ResponseBytes)
	gomega.Expect(probe.ResponseBytes*queryAmpRepeats).To(gomega.BeNumerically(">", queryAmpShimLimit),
		"the public parameters are too small for the attack: the network needs 64-bit parameters")

	logs := peerLogs(network)
	gomega.Expect(logs).NotTo(gomega.BeEmpty(), "no peer log found under %s: LogPeersToFile is off", network.TestDir)

	// Funds for the load.
	const typ = "EUR"
	IssueCash(network, "", typ, 30, bob, auditor, true, issuer)
	CheckBalance(network, bob, "", typ, 30)

	var (
		issues, transfers, reads queryAmpCounters
		attacks                  queryAmpCounters
		rejected                 int
		unexpected               []string
		wg                       sync.WaitGroup
		stop                     = make(chan struct{})
		attackStop               = make(chan struct{})
		attackMu                 sync.Mutex
	)
	loop := func(done <-chan struct{}, pause time.Duration, f func() error, c *queryAmpCounters) {
		defer wg.Done()
		for {
			select {
			case <-done:
				return
			default:
			}
			start := time.Now()
			err := f()
			c.record(time.Since(start), err)
			select {
			case <-done:
				return
			case <-time.After(pause):
			}
		}
	}

	wg.Add(3)
	go loop(stop, 0, func() error { // issuer issues 1 EUR to bob
		_, err := network.Client(issuer.ReplicaName()).CallView(context.Background(), "issue", common.JSONMarshall(&views.IssueCash{
			Anonymous: true, Auditor: auditor.Id(), TokenType: typ, Quantity: 1,
			Recipient: network.Identity(bob.Id()), RecipientEID: bob.Id(),
		}))

		return err
	}, &issues)
	go loop(stop, 0, func() error { // bob transfers 1 EUR to charlie
		_, err := network.Client(bob.ReplicaName()).CallView(context.Background(), "transfer", common.JSONMarshall(&views.Transfer{
			Auditor: auditor.Id(), Type: typ, Amount: 1,
			Recipient: network.Identity(charlie.Id()), RecipientEID: charlie.Id(),
		}))

		return err
	}, &transfers)
	go loop(stop, 500*time.Millisecond, func() error { // charlie reads the public parameters
		res, err := tccQuery(network, charlie, &views.TCCQuery{Function: "queryPublicParams"})
		if err != nil {
			return err
		}
		if res.Error != "" {
			return errors.New(res.Error)
		}

		return nil
	}, &reads)

	time.Sleep(queryAmpBaseline)
	ginkgo.GinkgoWriter.Printf("BASELINE issues: %s | transfers: %s | pp reads: %s\n", &issues, &transfers, &reads)
	offsets := logOffsets(logs)
	baselineFails := issues.fail + transfers.fail + reads.fail

	for range queryAmpAttackers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				select {
				case <-attackStop:
					return
				default:
				}
				start := time.Now()
				res, err := tccQuery(network, alice, &views.TCCQuery{Function: "queryStates", SetupKeyRepeats: queryAmpRepeats})
				switch {
				case err != nil:
					attacks.record(time.Since(start), err)
				case strings.Contains(res.Error, queryAmpRejected) && res.ResponseBytes == 0:
					attackMu.Lock()
					rejected++
					attackMu.Unlock()
					attacks.record(time.Since(start), nil)
				default:
					attackMu.Lock()
					unexpected = append(unexpected, fmt.Sprintf("request=%dB response=%dB err=%q", res.RequestBytes, res.ResponseBytes, res.Error))
					attackMu.Unlock()
					attacks.record(time.Since(start), errors.New("attack query not rejected"))
				}
			}
		}()
	}
	time.Sleep(queryAmpAttack)
	close(attackStop)
	// let the last attack queries finish before the honest load stops
	time.Sleep(3 * time.Second)
	close(stop)
	wg.Wait()

	since := logsSince(offsets)
	crashes := strings.Count(since, queryAmpCrash)
	commits := commitTimes(since)
	ginkgo.GinkgoWriter.Printf("ATTACK queries=%d rejected=%d unexpected=%d | tcc crashes=%d | max block commit during attack=%dms (%d blocks)\n",
		attacks.ok+attacks.fail, rejected, len(unexpected), crashes, maxInt(commits), len(commits))
	ginkgo.GinkgoWriter.Printf("ATTACK issues: %s | transfers: %s | pp reads: %s\n", &issues, &transfers, &reads)
	for _, u := range unexpected[:min(len(unexpected), 3)] {
		ginkgo.GinkgoWriter.Printf("ATTACK unexpected outcome: %s\n", u)
	}
	for _, f := range attacks.failures {
		ginkgo.GinkgoWriter.Printf("ATTACK failure: %s\n", f)
	}

	gomega.Expect(baselineFails).To(gomega.BeZero(), "the honest load fails without any attack")
	gomega.Expect(attacks.ok).To(gomega.BeNumerically(">", 0), "no attack query was sent")
	gomega.Expect(unexpected).To(gomega.BeEmpty(), "attack queries must be rejected with %q", queryAmpRejected)
	gomega.Expect(attacks.fail).To(gomega.BeZero(), "attack queries failed: %v", attacks.failures)
	gomega.Expect(crashes).To(gomega.BeZero(), "the token chaincode crashed")
	gomega.Expect(issues.fail).To(gomega.BeZero(), "issues failed during the attack: %v", issues.failures)
	gomega.Expect(transfers.fail).To(gomega.BeZero(), "transfers failed during the attack: %v", transfers.failures)
	gomega.Expect(reads.fail).To(gomega.BeZero(), "public parameter reads failed during the attack: %v", reads.failures)

	// Afterwards the chaincode answers as before.
	after, err := tccQuery(network, alice, &views.TCCQuery{Function: "queryStates", SetupKeyRepeats: 1})
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	gomega.Expect(after.Error).To(gomega.BeEmpty())
	gomega.Expect(after.ResponseBytes).To(gomega.Equal(probe.ResponseBytes))
}
