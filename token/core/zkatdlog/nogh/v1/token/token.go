/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package token

import (
	"bytes"

	math "github.com/IBM/mathlib"
	fabtokenv1 "github.com/LFDT-Panurus/panurus/token/core/fabtoken/v1/actions"
	"github.com/LFDT-Panurus/panurus/token/core/zkatdlog/nogh/protos-go/utils"
	"github.com/LFDT-Panurus/panurus/token/core/zkatdlog/nogh/protos-go/v1/actions"
	ppproto "github.com/LFDT-Panurus/panurus/token/core/zkatdlog/nogh/protos-go/v1/pp"
	"github.com/LFDT-Panurus/panurus/token/core/zkatdlog/nogh/v1/crypto/hashsuite"
	math2 "github.com/LFDT-Panurus/panurus/token/core/zkatdlog/nogh/v1/crypto/math"
	noghv1 "github.com/LFDT-Panurus/panurus/token/core/zkatdlog/nogh/v1/setup"
	protosv1 "github.com/LFDT-Panurus/panurus/token/driver/protos-go/v1"
	"github.com/LFDT-Panurus/panurus/token/services/tokens/core/comm"
	"github.com/LFDT-Panurus/panurus/token/token"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/proto"
)

// Token represents a ZKAT-DLOG token without graph hiding.
// It encodes the token owner and the Pedersen commitment to its type, value, and blinding factor.
type Token comm.Token

// GetOwner returns the owner of the token.
func (t *Token) GetOwner() []byte {
	return t.Owner
}

// IsRedeem returns true if the token is a redemption (i.e., has no owner).
func (t *Token) IsRedeem() bool {
	return len(t.Owner) == 0
}

// Serialize marshals the Token into bytes, including its type information for proper unwrapping.
func (t *Token) Serialize() ([]byte, error) {
	data, err := utils.ToProtoG1(t.Data)
	if err != nil {
		return nil, errors.Wrapf(err, "failed to serialize output")
	}
	raw, err := proto.Marshal(&actions.Token{
		Owner: t.Owner,
		Data:  data,
	})
	if err != nil {
		return nil, errors.Wrapf(err, "failed serializing token")
	}

	return comm.WrapTokenWithType(raw)
}

// Deserialize unmarshals the Token from bytes and validates its type.
// It rejects a commitment that is not on curve.
func (t *Token) Deserialize(bytes []byte, curve math.CurveID) error {
	typed, err := comm.UnmarshalTypedToken(bytes)
	if err != nil {
		return errors.Wrapf(err, "failed deserializing token")
	}
	if typed.Type != comm.Type {
		return errors.Errorf("invalid token type [%v]", typed.Type)
	}
	token := &actions.Token{}
	if err := proto.Unmarshal(typed.Token, token); err != nil {
		return errors.Wrapf(err, "failed unmarshalling token")
	}
	t.Owner = token.Owner
	t.Data, err = utils.FromG1Proto(token.Data, curve)

	return err
}

// ToClear verifies the token commitment against the provided metadata and public parameters.
// If valid, it returns the token in cleartext (type, quantity, and owner).
func (t *Token) ToClear(meta *Metadata, pp *noghv1.PublicParams) (*token.Token, error) {
	if meta == nil {
		return nil, errors.New("cannot retrieve token in the clear: nil metadata")
	}
	if pp == nil {
		return nil, errors.New("cannot retrieve token in the clear: nil public parameters")
	}
	if pp.Curve < 0 || int(pp.Curve) >= len(math.Curves) {
		return nil, errors.Errorf("cannot retrieve token in the clear: invalid curve id [%d]", pp.Curve)
	}
	if t.Data == nil {
		return nil, ErrEmptyTokenData
	}
	com, err := commit([]*math.Zr{
		math.Curves[pp.Curve].HashToZr([]byte(meta.Type)),
		meta.Value,
		meta.BlindingFactor,
	}, pp.PedersenGenerators, math.Curves[pp.Curve])
	if err != nil {
		return nil, errors.Wrap(err, "cannot retrieve token in the clear: failed to check token data")
	}
	// check that token matches meta
	if !com.Equals(t.Data) {
		return nil, ErrTokenMismatch
	}

	return &token.Token{
		Type:     meta.Type,
		Quantity: "0x" + meta.Value.String(),
		Owner:    t.Owner,
	}, nil
}

// Validate checks if the token structure is well-formed.
func (t *Token) Validate(checkOwner bool) error {
	if checkOwner && len(t.Owner) == 0 {
		return ErrEmptyOwner
	}
	if t.Data == nil {
		return ErrEmptyTokenData
	}

	return nil
}

// computeTokens generates Pedersen commitments for a list of token metadata.
func computeTokens(tw []*Metadata, pp []*math.G1, c *math.Curve) ([]*math.G1, error) {
	tokens := make([]*math.G1, len(tw))
	var err error
	for i := range tw {
		hash := c.HashToZr([]byte(tw[i].Type))
		tokens[i], err = commit([]*math.Zr{hash, tw[i].Value, tw[i].BlindingFactor}, pp, c)
		if err != nil {
			return nil, errors.WithMessagef(err, "failed to compute token [%d]", i)
		}
	}

	return tokens, nil
}

// GetTokensWithWitness generates commitments and metadata for a given set of values and token type.
// For each token, it draws fresh randomness r from a cryptographically secure generator
// and commits with the blinding factor y = H(type, value, r).
// The metadata is always in HASHED mode, and no setting turns this off.
// hashID is the hash of the public parameters. It derives y, and the metadata records it,
// so that later readers derive y with the same hash even after the parameters change it.
// Nodes without HASHED support cannot open these commitments; see docs/upgradability.md for the rollout order.
func GetTokensWithWitness(values []uint64, tokenType token.Type, pp []*math.G1, c *math.Curve, hashID ppproto.HashID) ([]*math.G1, []*Metadata, error) {
	if c == nil {
		return nil, nil, errors.New("cannot get tokens with witness: please initialize curve")
	}
	suite, err := hashsuite.FromID(hashID)
	if err != nil {
		return nil, nil, errors.Wrap(err, "cannot get tokens with witness")
	}
	rand, err := c.Rand()
	if err != nil {
		return nil, nil, errors.Wrap(err, "cannot get tokens with witness")
	}
	rs := make([]*math.Zr, len(values))
	bfs := make([]*math.Zr, len(values))
	for i, v := range values {
		rs[i] = c.NewRandomZr(rand)
		bfs[i], err = deriveBlindingFactor(suite, c, tokenType, math2.NewCachedZrFromInt(c, v), rs[i])
		if err != nil {
			return nil, nil, errors.Wrap(err, "cannot get tokens with witness")
		}
	}
	coms, tw, err := GetTokensWithWitnessAndBF(values, bfs, tokenType, pp, c)
	if err != nil {
		return nil, nil, err
	}
	for i := range tw {
		tw[i].Randomness = rs[i]
		tw[i].HashID = int32(hashsuite.Canonical(hashID))
	}

	return coms, tw, nil
}

// GetTokensWithWitnessAndBF returns token commitments and metadata for the passed values, blinding factors, and type.
// This is useful for recomputing commitments during validation or testing.
func GetTokensWithWitnessAndBF(values []uint64, bfs []*math.Zr, tokenType token.Type, pp []*math.G1, c *math.Curve) ([]*math.G1, []*Metadata, error) {
	if c == nil {
		return nil, nil, errors.New("cannot get tokens with witness: please initialize curve")
	}
	if len(values) != len(bfs) {
		return nil, nil, errors.New("cannot get tokens with witness: values and bfs must have the same length")
	}
	tw := make([]*Metadata, len(values))
	for i, v := range values {
		tw[i] = &Metadata{
			BlindingFactor: bfs[i],
			Value:          math2.NewCachedZrFromInt(c, v),
			Type:           tokenType,
		}
	}
	tokens, err := computeTokens(tw, pp, c)
	if err != nil {
		return nil, nil, errors.Wrap(err, "cannot get tokens with witness")
	}

	return tokens, tw, nil
}

// Metadata contains the opening information (type, value, blinding factor) for a token commitment.
type Metadata comm.Metadata

// NewMetadata creates a slice of Metadata objects from the provided values and blinding factors.
func NewMetadata(curve math.CurveID, tokenType token.Type, values []uint64, bfs []*math.Zr) []*Metadata {
	witness := make([]*Metadata, len(values))
	for i, v := range values {
		witness[i] = &Metadata{
			Value:          math2.NewCachedZrFromInt(math.Curves[curve], v),
			BlindingFactor: bfs[i],
		}
		witness[i].Type = tokenType
	}

	return witness
}

// Deserialize unmarshals Metadata from bytes and validates its structure.
// It rejects scalars that are not on the passed curve, and it derives y on that curve.
// It rejects metadata without a value or a blinding factor; Serialize always writes both.
// On error, m is left unchanged.
func (m *Metadata) Deserialize(b []byte, curve math.CurveID) error {
	typed, err := comm.UnmarshalTypedToken(b)
	if err != nil {
		return errors.Wrapf(err, "failed deserializing metadata")
	}
	metadata := &actions.TokenMetadata{}
	if err := proto.Unmarshal(typed.Token, metadata); err != nil {
		return errors.Wrapf(err, "failed unmarshalling metadata")
	}
	tokenType := token.Type(metadata.Type)
	value, err := utils.FromZrProto(metadata.Value, curve)
	if err != nil {
		return errors.Wrapf(err, "failed to deserialize metadata")
	}
	bf, err := utils.FromZrProto(metadata.BlindingFactor, curve)
	if err != nil {
		return errors.Wrapf(err, "failed to deserialize metadata")
	}
	if bf == nil {
		return errors.Wrap(ErrEmptyBlindingFactor, "failed to deserialize metadata")
	}
	if err := math2.CheckBaseElement(bf, curve); err != nil {
		return errors.Wrapf(err, "failed to deserialize metadata: invalid blinding factor")
	}
	// Serialize always writes the value, so a missing value is malformed input
	if value == nil {
		return errors.Wrap(ErrEmptyValue, "failed to deserialize metadata")
	}
	if err := math2.CheckBaseElement(value, curve); err != nil {
		return errors.Wrapf(err, "failed to deserialize metadata: invalid value")
	}
	// the mode says what the wire field carries
	var randomness, blindingFactor *math.Zr
	var hashID int32
	switch metadata.BlindingFactorMode {
	case actions.BlindingFactorMode_BLINDING_FACTOR_MODE_DIRECT:
		if metadata.HashId != ppproto.HashID_HASH_ID_UNSPECIFIED {
			return errors.New("failed to deserialize metadata: hash id set in direct mode")
		}
		blindingFactor = bf
	case actions.BlindingFactorMode_BLINDING_FACTOR_MODE_HASHED:
		// the wire field carries r, and y is derived on the passed curve with the recorded hash
		suite, err := hashsuite.FromID(metadata.HashId)
		if err != nil {
			return errors.Wrapf(err, "failed to deserialize metadata")
		}
		hashID = int32(hashsuite.Canonical(metadata.HashId))
		randomness = bf
		blindingFactor, err = deriveBlindingFactor(suite, math.Curves[curve], tokenType, value, bf)
		if err != nil {
			return errors.Wrapf(err, "failed to derive blinding factor")
		}
	default:
		return errors.Errorf("invalid blinding factor mode [%d]", metadata.BlindingFactorMode)
	}
	m.Type = tokenType
	m.Value = value
	m.BlindingFactor = blindingFactor
	m.Randomness = randomness
	m.HashID = hashID
	m.Issuer = nil
	if metadata.Issuer != nil {
		m.Issuer = metadata.Issuer.Raw
	}

	return nil
}

// Serialize marshals Metadata into bytes, including its type information for proper unwrapping.
func (m *Metadata) Serialize() ([]byte, error) {
	value, err := utils.ToProtoZr(m.Value)
	if err != nil {
		return nil, errors.Wrapf(err, "failed to serialize metadata")
	}
	// in hashed mode, the wire field carries r, and y is derived
	wireBF := m.BlindingFactor
	mode := actions.BlindingFactorMode_BLINDING_FACTOR_MODE_DIRECT
	var hashID ppproto.HashID
	if m.Randomness == nil {
		if m.HashID != 0 {
			return nil, errors.New("failed to serialize metadata: hash id set without randomness")
		}
	} else {
		suite, err := hashsuite.FromID(ppproto.HashID(m.HashID))
		if err != nil {
			return nil, errors.Wrapf(err, "failed to serialize metadata")
		}
		hashID = hashsuite.Canonical(ppproto.HashID(m.HashID))
		// the reader derives y from r on the curve of the value, so r must be on that curve, and y must match
		if m.Value == nil || m.BlindingFactor == nil ||
			m.Value.CurveID() != m.Randomness.CurveID() || m.Value.CurveID() != m.BlindingFactor.CurveID() {
			return nil, errors.New("failed to serialize metadata: value, blinding factor and randomness must be on the same curve")
		}
		y, err := deriveBlindingFactor(suite, math.Curves[m.Value.CurveID()], m.Type, m.Value, m.Randomness)
		if err != nil {
			return nil, errors.Wrapf(err, "failed to serialize metadata")
		}
		if !y.Equals(m.BlindingFactor) {
			return nil, errors.New("failed to serialize metadata: blinding factor does not match H(type, value, randomness)")
		}
		wireBF = m.Randomness
		mode = actions.BlindingFactorMode_BLINDING_FACTOR_MODE_HASHED
	}
	blindingFactor, err := utils.ToProtoZr(wireBF)
	if err != nil {
		return nil, errors.Wrapf(err, "failed to serialize metadata")
	}
	raw, err := proto.Marshal(&actions.TokenMetadata{
		Type:           string(m.Type),
		Value:          value,
		BlindingFactor: blindingFactor,
		Issuer:         &protosv1.Identity{Raw: m.Issuer},

		BlindingFactorMode: mode,
		HashId:             hashID,
	})
	if err != nil {
		return nil, errors.Wrapf(err, "failed serializing token")
	}

	return comm.WrapMetadataWithType(raw)
}

// Clone creates a deep copy of the Metadata.
func (m *Metadata) Clone() *Metadata {
	if m == nil {
		return nil
	}
	clone := &Metadata{
		Type:   m.Type,
		HashID: m.HashID,
		Issuer: bytes.Clone(m.Issuer),
	}
	if m.BlindingFactor != nil {
		clone.BlindingFactor = m.BlindingFactor.Copy()
	}
	if m.Randomness != nil {
		clone.Randomness = m.Randomness.Copy()
	}
	if m.Value != nil {
		clone.Value = m.Value.Copy()
	}

	return clone
}

// Validate ensures the Metadata is well-formed and checks the presence of the issuer if required.
func (m *Metadata) Validate(checkIssuer bool) error {
	if len(m.Type) == 0 {
		return ErrEmptyType
	}
	if m.Value == nil {
		return ErrEmptyValue
	}
	if m.BlindingFactor == nil {
		return ErrEmptyBlindingFactor
	}
	if checkIssuer && len(m.Issuer) == 0 {
		return ErrMissingIssuer
	}
	if !checkIssuer && len(m.Issuer) != 0 {
		return ErrUnexpectedIssuer
	}

	return nil
}

// commit computes a Pedersen commitment to a vector of field elements using the provided generators.
func commit(vector []*math.Zr, generators []*math.G1, c *math.Curve) (*math.G1, error) {
	if len(generators) < len(vector) {
		return nil, errors.Errorf("insufficient generators: expecting at least [%d], got [%d]", len(vector), len(generators))
	}
	com := c.NewG1()
	for i := range vector {
		if vector[i] == nil {
			return nil, ErrNilCommitElement
		}
		com.Add(generators[i].Mul(vector[i]))
	}

	return com, nil
}

// UpgradeWitness contains the original Fabtoken output and the blinding factor
// used to create the upgraded ZKAT-DLOG commitment.
type UpgradeWitness struct {
	FabToken *fabtokenv1.Output
	// BlindingFactor is the blinding factor used to commit type and value
	BlindingFactor *math.Zr
}

// Validate ensures the UpgradeWitness is well-formed.
func (u *UpgradeWitness) Validate() error {
	if u.FabToken == nil {
		return ErrMissingFabToken
	}
	if len(u.FabToken.Owner) == 0 {
		return ErrMissingFabTokenOwner
	}
	if len(u.FabToken.Type) == 0 {
		return ErrMissingFabTokenType
	}
	if len(u.FabToken.Quantity) == 0 {
		return ErrMissingFabTokenQuantity
	}
	if u.BlindingFactor == nil {
		return ErrMissingUpgradeBlindingFactor
	}

	return nil
}
