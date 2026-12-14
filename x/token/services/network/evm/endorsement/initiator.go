/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package endorsement

import (
	"bytes"
	"context"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"
	"github.com/hyperledger-labs/fabric-smart-client/platform/view/view"

	session2 "github.com/LFDT-Panurus/panurus/token/services/utils/json/session"
	"github.com/LFDT-Panurus/panurus/x/token/services/network/evm/eip712"
	"github.com/LFDT-Panurus/panurus/x/token/services/network/evm/keys"
	"github.com/LFDT-Panurus/panurus/x/token/services/network/evm/statedelta"
)

// responseTimeout bounds how long the initiator waits for one endorser's reply.
const responseTimeout = 30 * time.Second

// maxReportedDeclines bounds how many per-endorser reasons a failed collection spells out.
const maxReportedDeclines = 5

// maxWireResponseBytes caps the raw JSON envelope frame accepted by Initiator.requestFrom before
// json.Unmarshal runs, preventing a compromised endorser from triggering unbounded memory
// allocation during JSON and base64 decoding.
const maxWireResponseBytes = 6 << 20

// Result is what a completed endorsement yields: the delta to apply and the collected quorum of
// signatures over its EIP-712 digest. The driver's RequestApproval wraps it into the network
// envelope; Broadcast ABI-encodes applyStateDelta(delta, endorsements).
type Result struct {
	// Anchor is the token-request anchor the endorsement is for.
	Anchor string
	// Delta is the StateDelta the quorum agreed on and the transaction will apply. It comes from the
	// endorsers, not from the initiator.
	Delta *statedelta.StateDelta
	// Endorsements are the collected 65-byte {r,s,v} signatures, one per distinct endorser, in the
	// order they were collected. Each has been recovered to a registered endorser and de-duplicated
	// against the digest of Delta, so the set satisfies the contract's threshold and distinct-signer
	// rules.
	Endorsements [][]byte
}

// Initiator collects a threshold of endorser signatures over one request and assembles them into a
// Result. It is the EVM analog of the Fabric RequestApprovalView: it opens a session to
// each registered endorser, sends the request, and gathers the replies.
//
// It does no validation and builds no StateDelta of its own. Validating a token request and
// translating it is the endorsers' job, and it is what this whole flow exists to delegate; each
// endorser returns the delta it built alongside its signature, exactly as a Fabric endorser returns
// the RWSet inside its proposal response. Rebuilding the delta locally would mean an initiator
// repeating every endorser's work, reading the chain itself, and failing the transaction whenever its
// own view of public parameters or ledger state differed from theirs. None of that buys a security
// property: the contract's rule is that a threshold of registered endorsers signed the digest, and a
// quorum that wanted to submit something else would not need the initiator at all.
//
// What it does check is cheap and needs no validator: that a returned delta is bound to the anchor it
// asked about and is structurally well formed, that each signature recovers to a registered endorser
// over that delta's own digest, and that the endorsers counted are distinct. This mirrors the
// contract's rules (recover, authorize, distinct), so the initiator never assembles a quorum the
// contract would reject.
type Initiator struct {
	registry  *Registry
	threshold int
	domain    eip712.Domain
	request   *EndorseRequest
}

// NewInitiator returns an Initiator for one request. threshold is the number of distinct endorser
// signatures the quorum requires.
func NewInitiator(registry *Registry, threshold int, domain eip712.Domain, request *EndorseRequest) *Initiator {
	return &Initiator{
		registry:  registry,
		threshold: threshold,
		domain:    domain,
		request:   request,
	}
}

// baseViewContext is an unexported alias for embedding view.Context without colliding with its
// Context() method name.
type baseViewContext = view.Context

// cancelViewContext overrides Context() on a view.Context with a per-round cancellable context so
// typed session operations unblock immediately when a quorum is reached or the round is cancelled.
type cancelViewContext struct {
	baseViewContext
	ctx context.Context //nolint:containedctx
}

func (c *cancelViewContext) Context() context.Context { return c.ctx }

// Call implements the FSC initiator view: request an endorsement from each registered endorser over
// its own session and assemble the quorum. It returns the *Result.
//
// When a quorum is reached (or the caller cancels), all remaining in-flight goroutines are cancelled,
// their sessions are closed, and Call waits for them to exit before returning so no goroutine leaks
// or races with FSC's view.Context.Dispose().
func (i *Initiator) Call(viewCtx view.Context) (any, error) {
	roundCtx, cancel := context.WithCancel(viewCtx.Context())
	wrappedCtx := &cancelViewContext{baseViewContext: viewCtx, ctx: roundCtx}

	var (
		mu       sync.Mutex
		closed   bool
		sessions []view.Session
		wg       sync.WaitGroup
	)
	defer func() {
		cancel()
		mu.Lock()
		closed = true
		toClose := sessions
		sessions = nil
		mu.Unlock()
		for _, s := range toClose {
			s.Close()
		}
		wg.Wait()
	}()

	return i.Collect(roundCtx, func(party view.Identity) (*EndorseResponse, error) {
		mu.Lock()
		if closed {
			mu.Unlock()

			return nil, context.Canceled
		}
		wg.Add(1)
		mu.Unlock()
		defer wg.Done()

		return i.requestFrom(wrappedCtx, party, &mu, &closed, &sessions)
	})
}

// requestFrom performs one endorsement round-trip over a fresh session to party.
func (i *Initiator) requestFrom(
	viewCtx view.Context,
	party view.Identity,
	mu *sync.Mutex,
	closed *bool,
	sessions *[]view.Session,
) (*EndorseResponse, error) {
	if err := viewCtx.Context().Err(); err != nil {
		return nil, err
	}
	s, err := viewCtx.GetSession(viewCtx.Initiator(), party)
	if err != nil {
		return nil, errors.Wrapf(err, "failed to open session to endorser [%s]", party)
	}
	mu.Lock()
	if *closed {
		mu.Unlock()
		s.Close()

		return nil, context.Canceled
	}
	*sessions = append(*sessions, s)
	mu.Unlock()

	ts := session2.NewTypedSession(viewCtx, s)
	if err := ts.SendTyped(viewCtx.Context(), i.request, TypeEndorseRequest); err != nil {
		return nil, errors.Wrapf(err, "failed to send request to endorser [%s]", party)
	}
	raw, err := ts.ReceiveRawWithTimeout(responseTimeout)
	if err != nil {
		return nil, errors.Wrapf(err, "failed to receive response from endorser [%s]", party)
	}
	if len(raw) > maxWireResponseBytes {
		return nil, errors.Errorf("endorse response from [%s]: wire payload too large (%d bytes exceeds %d)",
			party, len(raw), maxWireResponseBytes)
	}
	var resp EndorseResponse
	if err := session2.UnwrapBody(raw, TypeEndorseResponse, &resp); err != nil {
		return nil, errors.Wrapf(err, "failed to receive response from endorser [%s]", party)
	}

	return &resp, nil
}

// agreement accumulates the signatures collected over one delta. Endorsers that validated the same
// request must translate it into byte-identical deltas (see "StateDelta determinism" in
// docs/services/network-ethereum-internals.md), so a healthy network produces exactly one of these.
// Keying them by digest is what makes a divergent endorser merely ignored rather than able to break
// every transaction it takes part in.
type agreement struct {
	delta      *statedelta.StateDelta
	signatures [][]byte
	signers    map[string]struct{}
}

// Collect drives the assembly independently of the session transport: for each registered endorser it
// calls endorse, checks the reply, and accumulates distinct valid signatures per delta until one delta
// reaches the threshold. Separating it from Call keeps the quorum logic testable without an FSC
// runtime.
//
// A single endorser's failure (declined, unreachable, malformed or unauthorized signature, or a delta
// that does not belong to this request) is not fatal: the initiator moves on and still succeeds if
// enough others agree. It fails only when no single delta collected threshold distinct signatures.
func (i *Initiator) Collect(ctx context.Context, endorse func(view.Identity) (*EndorseResponse, error)) (*Result, error) {
	anchor, err := keys.AnchorFromTxID(i.request.Anchor)
	if err != nil {
		return nil, errors.Wrapf(err, "invalid anchor [%s]", i.request.Anchor)
	}
	if err := ctx.Err(); err != nil {
		return nil, errors.Wrap(err, "endorsement collection interrupted")
	}

	parties := i.registry.Identities()
	type outcome struct {
		party view.Identity
		resp  *EndorseResponse
		err   error
	}
	// Fan out concurrently across all registered endorsers so a single unresponsive endorser at the
	// front of the registry cannot stall every transaction for responseTimeout before the healthy
	// endorsers are even asked. The buffered channel lets remaining goroutines exit cleanly once
	// quorum is reached.
	results := make(chan outcome, len(parties))
	for _, party := range parties {
		go func(p view.Identity) {
			resp, err := endorse(p)
			results <- outcome{party: p, resp: resp, err: err}
		}(party)
	}

	agreed := make(map[[32]byte]*agreement, 1)
	seenSigners := make(map[string]struct{}, len(parties))
	declined := make([]string, 0, len(parties))
	causes := make([]error, 0, len(parties))

	for range parties {
		var out outcome
		select {
		case <-ctx.Done():
			return nil, errors.Wrap(ctx.Err(), "endorsement collection interrupted")
		case out = <-results:
		}

		party, resp, err := out.party, out.resp, out.err
		if err != nil {
			logger.Debugf("endorser [%s] did not respond: %v", party, err)
			declined = append(declined, party.String()+" did not respond: "+err.Error())

			continue
		}
		if resp == nil {
			logger.Debugf("endorser [%s] returned a nil response", party)
			declined = append(declined, party.String()+" returned a nil response")

			continue
		}
		if err := resp.Error(); err != nil {
			logger.Debugf("endorser [%s] declined: %v", party, err)
			declined = append(declined, party.String()+" declined: "+err.Error())
			if errors.Is(err, ErrStalePublicParams) {
				causes = append(causes, err)
			}

			continue
		}
		if err := i.bind(anchor, resp.Delta); err != nil {
			logger.Debugf("discarding delta from [%s]: %v", party, err)
			declined = append(declined, party.String()+" returned an unusable delta: "+err.Error())
			causes = append(causes, err)

			continue
		}

		digest := eip712.Digest(i.domain, resp.Delta)
		signer, expectedParty, err := i.verify(digest, resp.Signature)
		if err != nil {
			logger.Debugf("discarding signature from [%s]: %v", party, err)
			declined = append(declined, party.String()+" returned an unusable signature: "+err.Error())
			causes = append(causes, err)

			continue
		}
		if !expectedParty.Equal(party) {
			logger.Debugf("discarding signature from [%s]: recovered signer [%s] belongs to [%s]", party, signer, expectedParty)
			declined = append(declined, party.String()+" returned signature of different endorser "+signer)
			if _, dup := seenSigners[signer]; dup {
				causes = append(causes, errors.Wrapf(ErrDuplicateSigner, "signer [%s]", signer))
			} else {
				causes = append(causes, errors.Wrapf(ErrUnknownSigner, "party [%s] signed as [%s]", party, signer))
			}
			seenSigners[signer] = struct{}{}

			continue
		}
		seenSigners[signer] = struct{}{}

		quorum, known := agreed[digest]
		if !known {
			quorum = &agreement{delta: resp.Delta, signers: make(map[string]struct{}, i.threshold)}
			agreed[digest] = quorum
			if len(agreed) > 1 {
				// Two endorsers validated the same request and translated it differently. That is a
				// determinism bug in the translator rather than a fault of either endorser, and it stays
				// invisible if it is only ever reported as a missing quorum.
				logger.Warnf("endorsers disagree on the delta for [%s]: %d distinct deltas so far",
					i.request.Anchor, len(agreed))
			}
		}
		if _, dup := quorum.signers[signer]; dup {
			logger.Debugf("discarding duplicate signature recovered to [%s]", signer)
			declined = append(declined, party.String()+" signed as already-counted endorser "+signer)
			causes = append(causes, errors.Wrapf(ErrDuplicateSigner, "signer [%s]", signer))

			continue
		}
		quorum.signers[signer] = struct{}{}
		quorum.signatures = append(quorum.signatures, resp.Signature)

		if len(quorum.signatures) >= i.threshold {
			return &Result{Anchor: i.request.Anchor, Delta: quorum.delta, Endorsements: quorum.signatures}, nil
		}
	}

	return nil, noQuorum(agreed, i.threshold, declined, causes)
}

// bind checks that a returned delta belongs to the request this initiator sent, using only what can be
// computed without a validator: the anchor is derived from the request, and the delta's own structural
// invariants must hold before it is encoded into a transaction.
//
// It deliberately does not check TokenRequestHash. That hash covers the validator's TokenRequestToSign
// attribute rather than the marshalled request the initiator holds, so reproducing it would mean
// running the validation this flow delegates. The endorsers bind it, and the contract stores what they
// signed.
func (i *Initiator) bind(anchor [keys.AnchorLength]byte, delta *statedelta.StateDelta) error {
	if delta.Anchor != anchor {
		return errors.Wrapf(ErrDeltaMismatch, "delta anchor [%x] is not the request anchor [%x]", delta.Anchor, anchor)
	}
	if err := delta.Validate(); err != nil {
		return errors.Wrapf(ErrDeltaMismatch, "malformed delta: %v", err)
	}
	// A setup request carries the exact parameters to commit, so unlike a token request the delta can be
	// checked against it without a validator. The check is symmetric: a setup request must be answered
	// with a setup delta whose parameters match, and a non-setup request must not be answered with a
	// setup delta. Both directions are cheap to enforce here and close the gap that would otherwise let
	// an endorser swap one request kind's delta for the other's while still signing a well-formed digest.
	if i.request != nil {
		switch i.request.Kind {
		case KindSetup:
			if !delta.IsSetup {
				return errors.Wrapf(ErrDeltaMismatch, "setup request answered with a non-setup delta")
			}
			if !bytes.Equal(delta.SetupParameters, i.request.PublicParamsRaw) {
				return errors.Wrapf(ErrDeltaMismatch, "delta setup parameters differ from the requested ones")
			}
		default:
			if delta.IsSetup {
				return errors.Wrapf(ErrDeltaMismatch, "non-setup request answered with a setup delta")
			}
		}
	}

	return nil
}

// verify recovers the signer from sig over digest and confirms it is a registered endorser. It
// returns the signer's registry key (its address hex) and registered FSC identity so the caller
// can bind the signature to the queried party and de-duplicate. An unknown signer is ErrUnknownSigner.
func (i *Initiator) verify(digest [32]byte, sig []byte) (string, view.Identity, error) {
	address, err := eip712.RecoverAddress(digest, sig)
	if err != nil {
		return "", nil, errors.Wrap(err, "failed to recover signer")
	}
	expectedParty, ok := i.registry.IdentityOf(address)
	if !ok {
		return "", nil, errors.Wrapf(ErrUnknownSigner, "address [%s]", address)
	}

	return address.Hex(), expectedParty, nil
}

// noQuorum reports why the collection ended without one. It separates too few endorsements from
// endorsers that answered but disagreed on the delta, because the second is a determinism failure in
// the translator and needs a different fix than an endorser that was simply unavailable.
//
// The per-endorser reasons are carried into the message rather than left in debug logs. "collected 0
// of 3" is the same sentence whether the endorsers were unreachable, declined the request, returned a
// delta for a different anchor, or signed with a key the registry does not know, and those are four
// different things to go and fix. An operator reading this error is usually not in a position to
// reproduce it at debug level.
//
// causes joins in the classifiable sentinel behind each per-endorser decline (ErrDeltaMismatch,
// ErrUnknownSigner, ErrDuplicateSigner), alongside ErrInsufficientEndorsements and, when the
// collection split across more than one delta, ErrDivergentDeltas. errors.Is on the result finds any
// of them: cockroachdb/errors' Join node is itself unwrapped by errors.Is, so wrapping it with Wrapf
// for the human-readable message does not hide what it wraps.
func noQuorum(agreed map[[32]byte]*agreement, threshold int, declined []string, causes []error) error {
	best := 0
	for _, quorum := range agreed {
		if len(quorum.signatures) > best {
			best = len(quorum.signatures)
		}
	}

	joined := make([]error, 0, len(causes)+2)
	joined = append(joined, ErrInsufficientEndorsements)
	if len(agreed) > 1 {
		joined = append(joined, ErrDivergentDeltas)
	}
	joined = append(joined, causes...)

	if len(agreed) > 1 {
		return errors.Wrapf(errors.Join(joined...),
			"endorsers signed %d distinct deltas, the largest agreement had %d of %d required%s",
			len(agreed), best, threshold, because(declined))
	}

	return errors.Wrapf(errors.Join(joined...),
		"collected %d of %d required%s", best, threshold, because(declined))
}

// because renders the collected decline reasons as a suffix, or nothing at all when there are none.
//
// The list is bounded: a large endorser set that is failing wholesale would otherwise put an
// unbounded, highly repetitive string into an error that gets wrapped and logged repeatedly. The
// first few reasons are what identifies the problem; the rest are almost always the same again.
func because(declined []string) string {
	if len(declined) == 0 {
		return ""
	}
	shown := declined
	suffix := ""
	if len(shown) > maxReportedDeclines {
		shown = shown[:maxReportedDeclines]
		suffix = ", and " + strconv.Itoa(len(declined)-maxReportedDeclines) + " more"
	}

	return " (" + strings.Join(shown, "; ") + suffix + ")"
}
