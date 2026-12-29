/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package crypto

import (
	"crypto/sha256"
	"hash"
	"io"
	"sync"
	"sync/atomic"

	"github.com/IBM/idemix/bbs"
	"github.com/IBM/idemix/bccsp/schemes/aries"
	"github.com/IBM/idemix/bccsp/schemes/dlog/bridge"
	dlogcrypto "github.com/IBM/idemix/bccsp/schemes/dlog/crypto"
	"github.com/IBM/idemix/bccsp/types"
	math "github.com/IBM/mathlib"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/errors"
	"golang.org/x/crypto/blake2b"
	"google.golang.org/protobuf/proto"
)

const (
	// maxCachedIPKBases bounds the decoded dlog issuer public key base cache per
	// streamingDLogNymScheme instance so untrusted or rotating keys cannot cause
	// unbounded memory growth.
	maxCachedIPKBases = 32

	// dlogSignLabel matches github.com/IBM/idemix/bccsp/schemes/dlog/crypto.signLabel.
	dlogSignLabel = "sign"

	// ariesNymSigLabel matches github.com/IBM/idemix/bccsp/schemes/aries.nymSigLabel.
	ariesNymSigLabel = "nym-sig"
)

var (
	dlogSignLabelBytes    = []byte(dlogSignLabel)
	ariesNymSigLabelBytes = []byte(ariesNymSigLabel)
	zeroPadChunk          [64]byte
	ariesF2192Bytes       = []byte{
		0x0, 0x0, 0x0, 0x0, 0x0, 0x0, 0x0, 0x1,
		0x0, 0x0, 0x0, 0x0, 0x0, 0x0, 0x0, 0x0,
		0x0, 0x0, 0x0, 0x0, 0x0, 0x0, 0x0, 0x0,
		0x0, 0x0, 0x0, 0x0, 0x0, 0x0, 0x0, 0x0,
	}
)

func writeZeroPad(h hash.Hash, n int) {
	for n > 0 {
		chunk := min(n, len(zeroPadChunk))
		_, _ = h.Write(zeroPadChunk[:chunk])
		n -= chunk
	}
}

type cachedDLogBases struct {
	pk    *dlogcrypto.IssuerPublicKey
	hSk   *math.G1
	hRand *math.G1
}

// streamingDLogNymScheme implements types.NymSignatureScheme for the dlog Idemix
// curves by streaming the Fiat-Shamir challenge directly into SHA-256 instead of
// allocating a contiguous proofData buffer proportional to len(digest).
//
// TODO: remove this local wrapper once github.com/IBM/idemix ships native
// streaming nym verification.
type streamingDLogNymScheme struct {
	curve      *math.Curve
	translator dlogcrypto.Translator
	fallback   *bridge.NymSignatureScheme

	fastBase atomic.Pointer[cachedDLogBases]
	mu       sync.RWMutex
	bases    map[*dlogcrypto.IssuerPublicKey]*cachedDLogBases
}

func newStreamingDLogNymScheme(curve *math.Curve, tr dlogcrypto.Translator) *streamingDLogNymScheme {
	return &streamingDLogNymScheme{
		curve:      curve,
		translator: tr,
		fallback: &bridge.NymSignatureScheme{
			Translator: tr,
			Idemix: &dlogcrypto.Idemix{
				Curve:      curve,
				Translator: tr,
			},
		},
		bases: make(map[*dlogcrypto.IssuerPublicKey]*cachedDLogBases, 4),
	}
}

// Sign delegates to the upstream bridge.NymSignatureScheme.
func (s *streamingDLogNymScheme) Sign(
	sk *math.Zr,
	nym *math.G1,
	rNym *math.Zr,
	ipk types.IssuerPublicKey,
	digest []byte,
) ([]byte, error) {
	return s.fallback.Sign(sk, nym, rNym, ipk, digest)
}

func (s *streamingDLogNymScheme) getBases(pk *dlogcrypto.IssuerPublicKey) (*math.G1, *math.G1, error) {
	if entry := s.fastBase.Load(); entry != nil && entry.pk == pk {
		return entry.hSk.Copy(), entry.hRand.Copy(), nil
	}

	s.mu.RLock()
	entry, ok := s.bases[pk]
	s.mu.RUnlock()
	if ok {
		s.fastBase.Store(entry)

		return entry.hSk.Copy(), entry.hRand.Copy(), nil
	}

	hSk, err := s.translator.G1FromProto(pk.GetHSk())
	if err != nil {
		return nil, nil, err
	}
	hRand, err := s.translator.G1FromProto(pk.GetHRand())
	if err != nil {
		return nil, nil, err
	}
	if hSk == nil || hRand == nil {
		return nil, nil, errors.New("invalid issuer public key: missing HSk or HRand")
	}

	newEntry := &cachedDLogBases{
		pk:    pk,
		hSk:   hSk,
		hRand: hRand,
	}

	s.mu.Lock()
	if len(s.bases) >= maxCachedIPKBases {
		clear(s.bases)
	}
	s.bases[pk] = newEntry
	s.mu.Unlock()
	s.fastBase.Store(newEntry)

	return hSk.Copy(), hRand.Copy(), nil
}

// Verify verifies a dlog Idemix pseudonym signature without copying digest into a
// contiguous proofData buffer.
func (s *streamingDLogNymScheme) Verify(
	ipk types.IssuerPublicKey,
	nym *math.G1,
	signature, digest []byte,
	_ int,
) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = errors.Errorf("failure [%v]", r)
		}
	}()

	iipk, ok := ipk.(*bridge.IssuerPublicKey)
	if !ok || iipk == nil || iipk.PK == nil {
		return errors.Errorf("invalid issuer public key, expected *IssuerPublicKey, got [%T]", ipk)
	}
	if nym == nil {
		return errors.New("invalid nym: nil")
	}

	sig := &dlogcrypto.NymSignature{}
	if err = proto.Unmarshal(signature, sig); err != nil {
		return errors.Wrap(err, "error unmarshalling signature")
	}

	// Preserve exact upstream behaviour for malformed oversized IPK hashes.
	ipkHash := iipk.PK.GetHash()
	scalarSize := s.curve.ScalarByteSize
	if len(ipkHash) > scalarSize {
		return sig.Ver(nym.Copy(), iipk.PK, digest, s.curve, s.translator)
	}

	proofC, err := s.curve.NewZrFromBytesCanonical(sig.GetProofC())
	if err != nil {
		return errors.Wrap(err, "pseudonym signature invalid: zero-knowledge proof is invalid: ProofC")
	}
	proofSSk, err := s.curve.NewZrFromBytesCanonical(sig.GetProofSSk())
	if err != nil {
		return errors.Wrap(err, "pseudonym signature invalid: zero-knowledge proof is invalid: ProofSSk")
	}
	proofSRNym, err := s.curve.NewZrFromBytesCanonical(sig.GetProofSRNym())
	if err != nil {
		return errors.Wrap(err, "pseudonym signature invalid: zero-knowledge proof is invalid: ProofSRNym")
	}
	nonce, err := s.curve.NewZrFromBytesCanonical(sig.GetNonce())
	if err != nil {
		return errors.Wrap(err, "pseudonym signature invalid: zero-knowledge proof is invalid: Nonce")
	}

	hSk, hRand, err := s.getBases(iipk.PK)
	if err != nil {
		return err
	}

	// Copy nym so AMCL's FP.reduce/BIG.norm inside Bytes() cannot mutate a
	// caller-shared *math.G1 concurrently across goroutines.
	nymCopy := nym.Copy()

	// Recompute t = hSk^{s_sk} * hRand^{s_rNym} - nym^{c}.
	t := hSk.Mul2(proofSSk, hRand, proofSRNym)
	t.Sub(nymCopy.Mul(proofC))

	// First Fiat-Shamir challenge: SHA-256("sign" || t || nym || ipkHashSlot || digest) mod GroupOrder.
	h := sha256.New()
	_, _ = h.Write(dlogSignLabelBytes)
	_, _ = h.Write(t.Bytes())
	_, _ = h.Write(nymCopy.Bytes())
	_, _ = h.Write(ipkHash)
	if pad := scalarSize - len(ipkHash); pad > 0 {
		writeZeroPad(h, pad)
	}
	_, _ = h.Write(digest)

	var sum [sha256.Size]byte
	h.Sum(sum[:0])
	c := s.curve.NewZrFromBytes(sum[:])
	c.Mod(s.curve.GroupOrder)

	// Second Fiat-Shamir challenge: HashToZr(c || nonce).
	var stackBuf [128]byte
	secondLen := 2 * scalarSize
	var second []byte
	if secondLen <= len(stackBuf) {
		second = stackBuf[:secondLen]
	} else {
		second = make([]byte, secondLen)
	}
	n := copy(second, c.Bytes())
	copy(second[n:], nonce.Bytes())

	if !proofC.Equals(s.curve.HashToZr(second)) {
		return errors.New("pseudonym signature invalid: zero-knowledge proof is invalid")
	}

	return nil
}

// streamingAriesNymScheme implements types.NymSignatureScheme for the Aries/BBS+
// Idemix curves by streaming the Fiat-Shamir challenge directly into BLAKE2b-384
// instead of allocating a contiguous challengeBytes buffer proportional to len(digest).
//
// TODO: remove this local wrapper once github.com/IBM/idemix ships native
// streaming nym verification.
type streamingAriesNymScheme struct {
	curve    *math.Curve
	f2192    *math.Zr
	fallback *aries.NymSigner
}

func newStreamingAriesNymScheme(curve *math.Curve, rng io.Reader) *streamingAriesNymScheme {
	return &streamingAriesNymScheme{
		curve: curve,
		f2192: curve.NewZrFromBytes(ariesF2192Bytes),
		fallback: &aries.NymSigner{
			Curve: curve,
			Rng:   rng,
		},
	}
}

// Sign delegates to the upstream aries.NymSigner.
func (s *streamingAriesNymScheme) Sign(
	sk *math.Zr,
	nym *math.G1,
	rNym *math.Zr,
	key types.IssuerPublicKey,
	digest []byte,
) ([]byte, error) {
	return s.fallback.Sign(sk, nym, rNym, key, digest)
}

func (s *streamingAriesNymScheme) okmToFr(okm []byte) *math.Zr {
	const (
		eightBytes = 8
		okmMiddle  = 24
	)

	var hi, lo [eightBytes + okmMiddle]byte
	copy(hi[eightBytes:], okm[:okmMiddle])
	copy(lo[eightBytes:], okm[okmMiddle:])

	elm := s.curve.NewZrFromBytes(hi[:])
	elm = elm.Mul(s.f2192)
	fr := s.curve.NewZrFromBytes(lo[:])

	return elm.Plus(fr)
}

// Verify verifies an Aries/BBS+ Idemix pseudonym signature without copying
// digest into a contiguous challengeBytes buffer.
func (s *streamingAriesNymScheme) Verify(
	key types.IssuerPublicKey,
	nym *math.G1,
	sigBytes, digest []byte,
	skIndex int,
) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = errors.Errorf("failure [%v]", r)
		}
	}()

	ipk, ok := key.(*aries.IssuerPublicKey)
	if !ok || ipk == nil {
		return errors.Errorf("invalid issuer public key, expected *IssuerPublicKey, got [%T]", key)
	}
	if nym == nil {
		return errors.New("invalid nym: nil")
	}
	if ipk.PKwG == nil || ipk.PKwG.H0 == nil {
		return errors.New("invalid issuer public key: missing generators")
	}
	if skIndex < 0 || skIndex >= len(ipk.PKwG.H) || ipk.PKwG.H[skIndex] == nil {
		return errors.Errorf("invalid sk index %d, expected in [0, %d)", skIndex, len(ipk.PKwG.H))
	}

	sig := &aries.NymSignature{}
	if err = proto.Unmarshal(sigBytes, sig); err != nil {
		return errors.Wrap(err, "error unmarshalling signature")
	}

	nymProof, err := bbs.NewBBSLib(s.curve).ParseProofG1(sig.MainSignature)
	if err != nil {
		return errors.Wrap(err, "parse nym proof")
	}
	if len(nymProof.Responses) < 2 {
		return errors.Errorf("invalid nym proof: expected at least 2 responses, got %d", len(nymProof.Responses))
	}

	h, err := blake2b.New384(nil)
	if err != nil {
		return errors.Wrap(err, "failed creating blake2b-384 hasher")
	}

	_, _ = h.Write(ariesNymSigLabelBytes)
	_, _ = h.Write(nym.Bytes())
	_, _ = h.Write(ipk.PKwG.H0.Bytes())
	_, _ = h.Write(ipk.PKwG.H[skIndex].Bytes())
	_, _ = h.Write(nymProof.Commitment.Bytes())
	_, _ = h.Write(digest)

	var okm [blake2b.Size384]byte
	proofChallenge := s.okmToFr(h.Sum(okm[:0]))

	h.Reset()
	_, _ = h.Write(proofChallenge.Bytes())
	_, _ = h.Write(sig.Nonce)
	proofChallenge = s.okmToFr(h.Sum(okm[:0]))

	return nymProof.Verify([]*math.G1{ipk.PKwG.H0, ipk.PKwG.H[skIndex]}, nym, proofChallenge)
}
