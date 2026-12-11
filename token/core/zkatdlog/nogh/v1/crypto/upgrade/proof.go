/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package upgrade

import (
	"github.com/LFDT-Panurus/panurus/token/core/common/encoding/json"
	"github.com/LFDT-Panurus/panurus/token/driver"
	"github.com/LFDT-Panurus/panurus/token/services/utils"
	"github.com/LFDT-Panurus/panurus/token/token"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"
)

// Proof represents the proof of ownership for tokens being upgraded.
type Proof struct {
	// Challenge is the random challenge provided by the system.
	Challenge driver.TokensUpgradeChallenge
	// Tokens is the list of tokens to be upgraded.
	Tokens []token.LedgerToken
	// Signatures is the list of signatures for each token in the list.
	Signatures []Signature
	// PublicParamsHashes carries, for each token in the list, the hash of the public
	// parameters that produced it. It is set only for commitment tokens, whose opening
	// requires the Pedersen bases of the generation that created them; fabtoken entries are
	// left nil because they carry their content in the clear. The hash is a lookup hint, not
	// a claim to be trusted: the verifier always re-checks that the referenced public
	// parameters generate the format the token was recorded with on the ledger.
	PublicParamsHashes []driver.PPHash
}

// Serialize marshals the Proof into a JSON byte slice.
func (p *Proof) Serialize() ([]byte, error) {
	return json.Marshal(p)
}

// Deserialize unmarshals a JSON byte slice into the Proof.
func (p *Proof) Deserialize(raw []byte) error {
	return json.Unmarshal(raw, p)
}

// upgradeDigestDomain separates upgrade proof digests from all other hashes.
const upgradeDigestDomain = "Panurus-Upgrade-SHA256-v1"

// SHA256Digest computes a domain-separated, length-prefixed SHA256 hash of the challenge and tokens.
func SHA256Digest(ch driver.TokensUpgradeChallenge, tokens []token.LedgerToken) ([]byte, error) {
	h := utils.NewSHA256Hasher()
	if err := errors.Join(
		h.AddUInt64(uint64(len(upgradeDigestDomain))),
		h.AddString(upgradeDigestDomain),
		h.AddUInt64(uint64(len(ch))),
		h.AddBytes(ch),
		h.AddUInt64(uint64(len(tokens))),
	); err != nil {
		return nil, errors.Wrapf(err, "failed to write challenge to hash")
	}
	for _, tok := range tokens {
		if err := errors.Join(
			h.AddUInt64(uint64(len(tok.ID.TxId))),
			h.AddString(tok.ID.TxId),
			h.AddUInt64(tok.ID.Index),
			h.AddUInt64(uint64(len(tok.Token))),
			h.AddBytes(tok.Token),
			h.AddUInt64(uint64(len(tok.TokenMetadata))),
			h.AddBytes(tok.TokenMetadata),
			h.AddUInt64(uint64(len(tok.Format))),
			h.AddString(string(tok.Format)),
		); err != nil {
			return nil, errors.Wrapf(err, "failed to write token to hash")
		}
	}

	return h.Digest(), nil
}
