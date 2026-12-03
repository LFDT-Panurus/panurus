/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package setup

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	math3 "math"
	"math/bits"
	"strconv"
	"sync/atomic"

	mathlib "github.com/IBM/mathlib"
	"github.com/LFDT-Panurus/panurus/token/core"
	"github.com/LFDT-Panurus/panurus/token/core/common/encoding/json"
	pp3 "github.com/LFDT-Panurus/panurus/token/core/common/encoding/pp"
	utils2 "github.com/LFDT-Panurus/panurus/token/core/zkatdlog/nogh/protos-go/utils"
	math2 "github.com/LFDT-Panurus/panurus/token/core/zkatdlog/nogh/protos-go/v1/math"
	"github.com/LFDT-Panurus/panurus/token/core/zkatdlog/nogh/protos-go/v1/pp"
	"github.com/LFDT-Panurus/panurus/token/core/zkatdlog/nogh/v1/crypto/math"
	"github.com/LFDT-Panurus/panurus/token/core/zkatdlog/nogh/v1/crypto/rp"
	executor "github.com/LFDT-Panurus/panurus/token/core/zkatdlog/nogh/v1/crypto/rp/executor"
	"github.com/LFDT-Panurus/panurus/token/driver"
	protosv1 "github.com/LFDT-Panurus/panurus/token/driver/protos-go/v1"
	pp2 "github.com/LFDT-Panurus/panurus/token/driver/protos-go/v1/pp"
	"github.com/LFDT-Panurus/panurus/token/services/utils/protos"
	"github.com/LFDT-Panurus/panurus/token/services/utils/slices"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/proto"
	"github.com/hyperledger-labs/fabric-smart-client/platform/common/utils/collections"
)

const (
	DLogNoGHDriverName = "zkatdlognogh"
	ProtocolV1         = driver.TokenDriverVersion(1)
)

var SupportedPrecisions = []uint64{16, 32, 64}

const (
	// defaultGeneratorLabel is the domain prefix of all generators when no GeneratorDomain is set.
	// It is frozen at the v1 value so that a driver version bump does not change the generators.
	defaultGeneratorLabel = "lfdt-panurus.zkatdlognogh.1."
	// customGeneratorLabelPrefix prefixes the label derived from a GeneratorDomain.
	customGeneratorLabelPrefix = "lfdt-panurus.zkatdlognogh.custom."
	// MaxGeneratorDomainLength is the maximum length in bytes of a GeneratorDomain.
	MaxGeneratorDomainLength = 128
)

// SetupParams contains all parameters needed to setup public parameters
type SetupParams struct {
	DriverName     driver.TokenDriverName
	DriverVersion  driver.TokenDriverVersion
	BitLength      uint64
	IdemixIssuerPK []byte
	CurveID        mathlib.CurveID
	ProofType      rp.ProofType
	// GeneratorDomain, if not empty, replaces the default domain of all generators.
	GeneratorDomain string
	// HashID selects the Fiat-Shamir hash. The zero value is SHA2-256.
	HashID pp.HashID
}

type CSPRangeProofParams struct {
	LeftGenerators  []*mathlib.G1
	RightGenerators []*mathlib.G1
	BitLength       uint64
}

func (rpp *CSPRangeProofParams) Validate(curveID mathlib.CurveID) error {
	if rpp.BitLength == 0 {
		return errors.New("invalid range proof parameters: bit length is zero")
	}
	if len(rpp.LeftGenerators) != len(rpp.RightGenerators) {
		return errors.Errorf("invalid range proof parameters: the size of the left generators does not match the size of the right generators [%d vs, %d]", len(rpp.LeftGenerators), len(rpp.RightGenerators))
	}
	if err := math.CheckElements(rpp.LeftGenerators, curveID, rpp.BitLength+1); err != nil {
		return errors.Wrap(err, "invalid range proof parameters, left generators is invalid")
	}
	if err := math.CheckElements(rpp.RightGenerators, curveID, rpp.BitLength+1); err != nil {
		return errors.Wrap(err, "invalid range proof parameters, right generators is invalid")
	}

	return nil
}

func (rpp *CSPRangeProofParams) ToProtos() (*pp.CSPRangeProofParams, error) {
	lefGenerators, err := utils2.ToProtoG1Slice(rpp.LeftGenerators)
	if err != nil {
		return nil, errors.Wrapf(err, "failed to convert left generators to protos")
	}
	rightGenerators, err := utils2.ToProtoG1Slice(rpp.RightGenerators)
	if err != nil {
		return nil, errors.Wrapf(err, "failed to convert right generators to protos")
	}
	rangeProofParams := &pp.CSPRangeProofParams{
		LeftGenerators:  lefGenerators,
		RightGenerators: rightGenerators,
		BitLength:       rpp.BitLength,
	}

	return rangeProofParams, nil
}

// FromProto populates rpp from params, rejecting generators not on curve.
func (rpp *CSPRangeProofParams) FromProto(params *pp.CSPRangeProofParams, curve mathlib.CurveID) error {
	if params == nil {
		return nil
	}
	rpp.BitLength = params.BitLength
	var err error
	rpp.LeftGenerators, err = utils2.FromG1ProtoSlice(params.LeftGenerators, curve)
	if err != nil {
		return errors.Wrapf(err, "failed to convert left generators to protos")
	}
	rpp.RightGenerators, err = utils2.FromG1ProtoSlice(params.RightGenerators, curve)
	if err != nil {
		return errors.Wrapf(err, "failed to convert right generators to protos")
	}

	return nil
}

type RangeProofParams struct {
	LeftGenerators  []*mathlib.G1
	RightGenerators []*mathlib.G1
	P               *mathlib.G1
	Q               *mathlib.G1
	BitLength       uint64
	NumberOfRounds  uint64
}

func (rpp *RangeProofParams) Validate(curveID mathlib.CurveID) error {
	if rpp.BitLength == 0 {
		return errors.New("invalid range proof parameters: bit length is zero")
	}
	if rpp.NumberOfRounds == 0 {
		return errors.New("invalid range proof parameters: number of rounds is zero")
	}
	if rpp.NumberOfRounds > 64 {
		return errors.New("invalid range proof parameters: number of rounds must be smaller or equal to 64")
	}
	if rpp.BitLength != uint64(1<<rpp.NumberOfRounds) {
		return errors.Errorf("invalid range proof parameters: bit length should be %d\n", uint64(1<<rpp.NumberOfRounds))
	}
	if len(rpp.LeftGenerators) != len(rpp.RightGenerators) {
		return errors.Errorf("invalid range proof parameters: the size of the left generators does not match the size of the right generators [%d vs, %d]", len(rpp.LeftGenerators), len(rpp.RightGenerators))
	}
	if err := math.CheckElement(rpp.Q, curveID); err != nil {
		return errors.Wrapf(err, "invalid range proof parameters: generator Q is invalid")
	}
	if err := math.CheckElement(rpp.P, curveID); err != nil {
		return errors.Wrapf(err, "invalid range proof parameters: generator P is invalid")
	}
	if err := math.CheckElements(rpp.LeftGenerators, curveID, rpp.BitLength); err != nil {
		return errors.Wrap(err, "invalid range proof parameters, left generators is invalid")
	}
	if err := math.CheckElements(rpp.RightGenerators, curveID, rpp.BitLength); err != nil {
		return errors.Wrap(err, "invalid range proof parameters, right generators is invalid")
	}

	return nil
}

func (rpp *RangeProofParams) ToProtos() (*pp.RangeProofParams, error) {
	lefGenerators, err := utils2.ToProtoG1Slice(rpp.LeftGenerators)
	if err != nil {
		return nil, errors.Wrapf(err, "failed to convert left generators to protos")
	}
	rightGenerators, err := utils2.ToProtoG1Slice(rpp.RightGenerators)
	if err != nil {
		return nil, errors.Wrapf(err, "failed to convert right generators to protos")
	}
	p, err := utils2.ToProtoG1(rpp.P)
	if err != nil {
		return nil, errors.Wrapf(err, "failed to convert p to proto")
	}
	q, err := utils2.ToProtoG1(rpp.Q)
	if err != nil {
		return nil, errors.Wrapf(err, "failed to convert q to proto")
	}

	rangeProofParams := &pp.RangeProofParams{
		LeftGenerators:  lefGenerators,
		RightGenerators: rightGenerators,
		P:               p,
		Q:               q,
		BitLength:       rpp.BitLength,
		NumberOfRounds:  rpp.NumberOfRounds,
	}

	return rangeProofParams, nil
}

// FromProto populates rpp from params, rejecting generators not on curve.
func (rpp *RangeProofParams) FromProto(params *pp.RangeProofParams, curve mathlib.CurveID) error {
	if params == nil {
		return nil
	}
	rpp.NumberOfRounds = params.NumberOfRounds
	rpp.BitLength = params.BitLength
	var err error
	rpp.LeftGenerators, err = utils2.FromG1ProtoSlice(params.LeftGenerators, curve)
	if err != nil {
		return errors.Wrapf(err, "failed to convert left generators to protos")
	}
	rpp.RightGenerators, err = utils2.FromG1ProtoSlice(params.RightGenerators, curve)
	if err != nil {
		return errors.Wrapf(err, "failed to convert right generators to protos")
	}
	rpp.P, err = utils2.FromG1Proto(params.P, curve)
	if err != nil {
		return errors.Wrapf(err, "failed to convert p to proto")
	}
	rpp.Q, err = utils2.FromG1Proto(params.Q, curve)
	if err != nil {
		return errors.Wrapf(err, "failed to convert q to proto")
	}

	return nil
}

type IdemixIssuerPublicKey struct {
	PublicKey []byte
	Curve     mathlib.CurveID
}

func (i *IdemixIssuerPublicKey) ToProtos() (*pp.IdemixIssuerPublicKey, error) {
	if i.Curve < 0 {
		return nil, errors.New("invalid curve id")
	}

	return &pp.IdemixIssuerPublicKey{
		PublicKey: i.PublicKey,
		CurveId: &math2.CurveID{
			Id: uint64(i.Curve), // #nosec G115
		},
	}, nil
}

func (i *IdemixIssuerPublicKey) FromProtos(s *pp.IdemixIssuerPublicKey) error {
	if s.PublicKey == nil {
		return errors.New("invalid idemix public key, it is nil")
	}
	i.PublicKey = s.PublicKey
	if s.CurveId == nil {
		return errors.New("invalid idemix issuer public key")
	}
	if s.CurveId.Id > math3.MaxInt {
		return errors.New("curve id out of range")
	}
	i.Curve = mathlib.CurveID(s.CurveId.Id) // #nosec G115

	return nil
}

type PublicParams struct {
	// DriverName is the name of token driver this public params refer to.
	DriverName driver.TokenDriverName
	// DriverVersion is the version of token driver this public params refer to.
	DriverVersion driver.TokenDriverVersion
	// Curve is the pairing-friendly elliptic curve used for everything but Idemix.
	Curve mathlib.CurveID
	// PedersenGenerators contains the public parameters for the Pedersen commitment scheme.
	PedersenGenerators []*mathlib.G1
	// RangeProofParams contains the public parameters for the range proof scheme.
	RangeProofParams *RangeProofParams
	// IdemixIssuerPublicKeys contains the idemix issuer public keys
	// Wallets should prefer the use of keys valid under the public key whose index in the array is the smallest.
	IdemixIssuerPublicKeys []*IdemixIssuerPublicKey
	// Auditors is a list of the public keys of the auditor(s).
	AuditorIDs []driver.Identity
	// IssuerIDs is a list of public keys of the entities that can issue tokens.
	IssuerIDs []driver.Identity
	// MaxToken is the maximum quantity a token can hold
	MaxToken uint64
	// QuantityPrecision is the precision used to represent quantities
	QuantityPrecision uint64
	// ExtraData contains any extra custom data
	ExtraData           driver.Extras
	CSPRangeProofParams *CSPRangeProofParams
	// GeneratorDomain, if not empty, replaces the default domain from which all generators are derived.
	// Changing it rotates every generator and, with them, the token format.
	GeneratorDomain string
	// HashID selects the hash of the Fiat-Shamir transcripts. The zero value means SHA2-256.
	// Token types, generators and blinding factors always use SHA2-256, so changing HashID
	// does not affect tokens created earlier.
	// After changing HashID, call Validate: it rebuilds the CSP transcript header.
	// HASH_ID_SHA2_256 is serialized as unspecified, so both encode identically.
	HashID pp.HashID
	// ExecutorProvider is a runtime-only field (not serialized) that controls
	// how independent range proofs are executed. If nil, SerialProvider is used.
	ExecutorProvider executor.ExecutorProvider `json:"-"`
	// hash caches the value returned by Hash. It is set by Deserialize from the
	// raw bytes, or computed lazily by Hash, and cleared by the setters and by
	// DeserializeContainer. It is runtime-only and never serialized.
	hash atomic.Pointer[[]byte]
}

// NewPublicParamsFromBytes unmarshal the given serialized version of the public parameters
// for the given driver name and version.
// It is responsibility of the caller to validate the public parameters before using them.
func NewPublicParamsFromBytes(
	raw []byte,
	driverName driver.TokenDriverName,
	driverVersion driver.TokenDriverVersion,
) (*PublicParams, error) {
	pp := &PublicParams{}
	pp.DriverName = driverName
	pp.DriverVersion = driverVersion
	if err := pp.Deserialize(raw); err != nil {
		return nil, errors.Wrap(err, "failed parsing public parameters")
	}

	return pp, nil
}

func Setup(bitLength uint64, idemixIssuerPK []byte, curveID mathlib.CurveID) (*PublicParams, error) {
	return NewWith(SetupParams{
		DriverName:     DLogNoGHDriverName,
		DriverVersion:  ProtocolV1,
		BitLength:      bitLength,
		IdemixIssuerPK: idemixIssuerPK,
		CurveID:        curveID,
		ProofType:      rp.RangeProofType,
	})
}

// WithVersion is like Setup with the additional possibility to specify the version number
func WithVersion(bitLength uint64, idemixIssuerPK []byte, curveID mathlib.CurveID, version driver.TokenDriverVersion) (*PublicParams, error) {
	return WithVersionAndProofType(bitLength, idemixIssuerPK, curveID, version, rp.RangeProofType)
}

// WithVersionAndProofType is like WithVersion but also lets the caller choose the
// range-proof backend (rp.RangeProofType for BulletProof, rp.CSPRangeProofType for CSP).
func WithVersionAndProofType(bitLength uint64, idemixIssuerPK []byte, curveID mathlib.CurveID, version driver.TokenDriverVersion, proofType rp.ProofType) (*PublicParams, error) {
	return NewWith(SetupParams{
		DriverName:     DLogNoGHDriverName,
		DriverVersion:  version,
		BitLength:      bitLength,
		IdemixIssuerPK: idemixIssuerPK,
		CurveID:        curveID,
		ProofType:      proofType,
	})
}

func NewWith(params SetupParams) (*PublicParams, error) {
	if params.BitLength > 64 {
		return nil, errors.Errorf("invalid bit length [%d], should be smaller than 64", params.BitLength)
	}
	if params.BitLength == 0 {
		return nil, errors.New("invalid bit length, should be greater than 0")
	}
	if err := validateGeneratorDomain(params.GeneratorDomain); err != nil {
		return nil, err
	}
	if _, err := hashsuite.FromID(params.HashID); err != nil {
		return nil, err
	}
	pp := &PublicParams{
		DriverName:      params.DriverName,
		DriverVersion:   params.DriverVersion,
		Curve:           params.CurveID,
		GeneratorDomain: params.GeneratorDomain,
		HashID:          params.HashID,
		IdemixIssuerPublicKeys: []*IdemixIssuerPublicKey{
			{
				PublicKey: params.IdemixIssuerPK,
				Curve:     params.CurveID,
			},
		},
		QuantityPrecision: params.BitLength,
		ExtraData:         driver.Extras{},
	}
	if err := pp.GeneratePedersenParameters(); err != nil {
		return nil, errors.Wrapf(err, "failed to generated pedersen parameters")
	}

	// Generate range proof parameters based on proof type
	switch params.ProofType {
	case rp.RangeProofType:
		if err := pp.GenerateRangeProofParameters(params.BitLength); err != nil {
			return nil, errors.Wrapf(err, "failed to generated range-proof parameters")
		}
	case rp.CSPRangeProofType:
		if err := pp.GenerateCSPRangeProofParameters(params.BitLength); err != nil {
			return nil, errors.Wrapf(err, "failed to generated CSP range-proof parameters")
		}
	default:
		return nil, errors.Errorf("unrecognized range proof type: %d", params.ProofType)
	}

	pp.MaxToken = pp.ComputeMaxTokenValue()

	return pp, nil
}

func (p *PublicParams) TokenDriverName() driver.TokenDriverName {
	return p.DriverName
}

func (p *PublicParams) TokenDriverVersion() driver.TokenDriverVersion {
	return p.DriverVersion
}

func (p *PublicParams) CertificationDriver() string {
	return string(p.DriverName)
}

func (p *PublicParams) TokenDataHiding() bool {
	return true
}

func (p *PublicParams) GraphHiding() bool {
	return false
}

func (p *PublicParams) MaxTokenValue() uint64 {
	return p.MaxToken
}

func (p *PublicParams) Bytes() ([]byte, error) {
	return p.Serialize()
}

func (p *PublicParams) Auditors() []driver.Identity {
	return p.AuditorIDs
}

// Issuers returns the list of authorized issuers
func (p *PublicParams) Issuers() []driver.Identity {
	return p.IssuerIDs
}

func (p *PublicParams) Precision() uint64 {
	return p.QuantityPrecision
}

// Serialize validates the public parameters and returns their published encoding.
func (p *PublicParams) Serialize() ([]byte, error) {
	if err := p.Validate(); err != nil {
		return nil, errors.Wrapf(err, "failed to serialize public parameters")
	}

	return p.serialize()
}

// serialize returns the encoding of the public parameters without validating them.
func (p *PublicParams) serialize() ([]byte, error) {
	pg, err := utils2.ToProtoG1Slice(p.PedersenGenerators)
	if err != nil {
		return nil, errors.Wrapf(err, "failed to serialize public parameters")
	}
	var rpp *pp.RangeProofParams
	if p.RangeProofParams != nil {
		rpp, err = p.RangeProofParams.ToProtos()
		if err != nil {
			return nil, errors.Wrapf(err, "failed to serialize range proof parameters")
		}
	}
	var cspRPP *pp.CSPRangeProofParams
	if p.CSPRangeProofParams != nil {
		cspRPP, err = p.CSPRangeProofParams.ToProtos()
		if err != nil {
			return nil, errors.Wrapf(err, "failed to serialize csp-based range proof parameters")
		}
	}
	issuers, err := protos.ToProtosSliceFunc(p.IssuerIDs, func(id driver.Identity) (*protosv1.Identity, error) {
		return &protosv1.Identity{
			Raw: id,
		}, nil
	})
	if err != nil {
		return nil, errors.Wrapf(err, "failed to serialize issuer")
	}
	auditors, err := protos.ToProtosSliceFunc(p.AuditorIDs, func(id driver.Identity) (*protosv1.Identity, error) {
		return &protosv1.Identity{
			Raw: id,
		}, nil
	})
	if err != nil {
		return nil, errors.Wrapf(err, "failed to serialize auditor")
	}
	idemixIssuerPublicKeys, err := protos.ToProtosSlice[pp.IdemixIssuerPublicKey, *IdemixIssuerPublicKey](p.IdemixIssuerPublicKeys)
	if err != nil {
		return nil, errors.Wrapf(err, "failed to serialize idemix issuer public keys")
	}

	publicParams := &pp.PublicParameters{
		TokenDriverName:    string(p.DriverName),
		TokenDriverVersion: uint32(p.DriverVersion),
		CurveId: &math2.CurveID{
			Id: uint64(p.Curve), // #nosec G115
		},
		PedersenGenerators:     pg,
		RangeProofParams:       rpp,
		CspRangeProofParams:    cspRPP,
		IdemixIssuerPublicKeys: idemixIssuerPublicKeys,
		Auditors:               auditors,
		Issuers:                issuers,
		MaxToken:               p.MaxToken,
		QuantityPrecision:      p.QuantityPrecision,
		Metadata:               p.ExtraData,
		GeneratorDomain:        p.GeneratorDomain,
		HashId:                 hashsuite.Canonical(p.HashID),
	}
	raw, err := proto.Marshal(publicParams)
	if err != nil {
		return nil, err
	}

	return pp3.Marshal(&pp2.PublicParameters{
		Identifier: string(core.DriverIdentifier(p.DriverName, p.DriverVersion)),
		Raw:        raw,
	})
}

// deserializeIdentities converts a slice of protobuf identities into driver identities, passing
// through a nil entry as a nil identity.
func deserializeIdentities(raw []*protosv1.Identity) ([]driver.Identity, error) {
	return protos.FromProtosSliceFunc2(raw, func(id *protosv1.Identity) (driver.Identity, error) {
		if id == nil {
			return nil, nil
		}

		return id.Raw, nil
	})
}

// deserializeRangeProofParams deserializes the optional (mutually non-exclusive) range-proof and
// CSP-range-proof parameters from publicParams into p.
func (p *PublicParams) deserializeRangeProofParams(publicParams *pp.PublicParameters) error {
	if publicParams.GetRangeProofParams() != nil {
		p.RangeProofParams = &RangeProofParams{}
		if err := p.RangeProofParams.FromProto(publicParams.GetRangeProofParams(), p.Curve); err != nil {
			return errors.Wrapf(err, "failed to deserialize range proof parameters")
		}
	}

	if publicParams.GetCspRangeProofParams() != nil {
		p.CSPRangeProofParams = &CSPRangeProofParams{}
		if err := p.CSPRangeProofParams.FromProto(publicParams.GetCspRangeProofParams(), p.Curve); err != nil {
			return errors.Wrapf(err, "failed to deserialize csp range proof parameters")
		}
	}

	return nil
}

// Deserialize populates the public parameters from raw, their published
// serialization, and records sha256(raw) as their Hash.
func (p *PublicParams) Deserialize(raw []byte) error {
	container, err := pp3.Unmarshal(raw)
	if err != nil {
		return errors.Wrapf(err, "failed to deserialize public parameters")
	}
	if err := p.DeserializeContainer(container); err != nil {
		return err
	}
	h := sha256.Sum256(raw)
	p.setHash(h[:])

	return nil
}

// DeserializeContainer populates the public parameters from an already unmarshalled container.
// The container identifier must match the driver name and version set on the public parameters.
func (p *PublicParams) DeserializeContainer(container *pp2.PublicParameters) error {
	if container == nil {
		return errors.New("nil public parameters container")
	}
	// The raw bytes are not available here, so Hash falls back to re-serializing.
	p.resetHash()
	expectedID := string(core.DriverIdentifier(p.DriverName, p.DriverVersion))
	if container.Identifier != expectedID {
		return errors.Errorf(
			"invalid identifier, expecting [%s], got [%s]",
			expectedID,
			container.Identifier,
		)
	}

	publicParams := &pp.PublicParameters{}
	if err := proto.Unmarshal(container.Raw, publicParams); err != nil {
		return errors.Wrapf(err, "failed unmarshalling public parameters")
	}

	p.DriverName = driver.TokenDriverName(publicParams.TokenDriverName)
	p.DriverVersion = driver.TokenDriverVersion(publicParams.TokenDriverVersion)
	if publicParams.CurveId == nil {
		return errors.Errorf("invalid curve id, expecting curve id, got nil")
	}
	if publicParams.CurveId.Id > math3.MaxInt {
		return errors.New("curve id out of range")
	}
	p.Curve = mathlib.CurveID(publicParams.CurveId.Id) // #nosec G115
	p.MaxToken = publicParams.MaxToken
	p.QuantityPrecision = publicParams.QuantityPrecision
	pg, err := utils2.FromG1ProtoSlice(publicParams.PedersenGenerators, p.Curve)
	if err != nil {
		return errors.Wrapf(err, "failed to deserialize public parameters")
	}
	p.PedersenGenerators = pg
	issuers, err := deserializeIdentities(publicParams.Issuers)
	if err != nil {
		return errors.Wrapf(err, "failed to deserialize issuers")
	}
	p.IssuerIDs = issuers
	auditors, err := deserializeIdentities(publicParams.Auditors)
	if err != nil {
		return errors.Wrapf(err, "failed to deserialize issuers")
	}
	p.AuditorIDs = auditors

	p.IdemixIssuerPublicKeys = slices.GenericSliceOfPointers[IdemixIssuerPublicKey](len(publicParams.IdemixIssuerPublicKeys))
	err = protos.FromProtosSlice[pp.IdemixIssuerPublicKey, *IdemixIssuerPublicKey](publicParams.IdemixIssuerPublicKeys, p.IdemixIssuerPublicKeys)
	if err != nil {
		return errors.Wrapf(err, "failed to deserialize idemix issuer public keys")
	}

	if err := p.deserializeRangeProofParams(publicParams); err != nil {
		return err
	}

	p.ExtraData = publicParams.Metadata
	if p.ExtraData == nil {
		p.ExtraData = driver.Extras{}
	}
	p.GeneratorDomain = publicParams.GeneratorDomain
	if _, err := hashsuite.FromID(publicParams.HashId); err != nil {
		return errors.Wrapf(err, "invalid public parameters, hash id [%d]", publicParams.HashId)
	}
	// Canonical form: an explicit SHA2-256 on the wire is read as unspecified.
	p.HashID = hashsuite.Canonical(publicParams.HashId)

	return nil
}

// generatorLabel returns the public domain-separation prefix used to derive all generators.
// It does not depend on the driver version. A GeneratorDomain is length-prefixed so that it
// cannot be confused with the default label or with the generator suffixes.
func (p *PublicParams) generatorLabel() string {
	if p.GeneratorDomain == "" {
		return defaultGeneratorLabel
	}

	return customGeneratorLabelPrefix + strconv.Itoa(len(p.GeneratorDomain)) + ":" + p.GeneratorDomain + "."
}

// validateGeneratorDomain checks that domain is empty, or at most MaxGeneratorDomainLength
// bytes of printable ASCII.
func validateGeneratorDomain(domain string) error {
	if len(domain) > MaxGeneratorDomainLength {
		return errors.Errorf("invalid generator domain: length [%d] exceeds [%d]", len(domain), MaxGeneratorDomainLength)
	}
	for i := range len(domain) {
		if domain[i] < 0x20 || domain[i] > 0x7e {
			return errors.Errorf("invalid generator domain: non-printable byte at position [%d]", i)
		}
	}

	return nil
}

func (p *PublicParams) derivePedersenGenerators(label string) []*mathlib.G1 {
	curve := mathlib.Curves[p.Curve]
	gens := make([]*mathlib.G1, 3)
	for i := range gens {
		gens[i] = curve.HashToG1([]byte(label + "PedersenGenerators." + strconv.Itoa(i)))
	}

	return gens
}

func (p *PublicParams) deriveRangeProofParams(label string, bitLength uint64) *RangeProofParams {
	curve := mathlib.Curves[p.Curve]
	rpp := &RangeProofParams{
		P:               curve.HashToG1([]byte(label + "RangeProof.P")),
		Q:               curve.HashToG1([]byte(label + "RangeProof.Q")),
		BitLength:       bitLength,
		NumberOfRounds:  log2(bitLength),
		LeftGenerators:  make([]*mathlib.G1, bitLength),
		RightGenerators: make([]*mathlib.G1, bitLength),
	}
	for i := range bitLength {
		rpp.LeftGenerators[i] = curve.HashToG1([]byte(label + "RangeProof.L." + strconv.FormatUint(i, 10)))
		rpp.RightGenerators[i] = curve.HashToG1([]byte(label + "RangeProof.R." + strconv.FormatUint(i, 10)))
	}

	return rpp
}

func (p *PublicParams) deriveCSPRangeProofParams(label string, bitLength uint64) *CSPRangeProofParams {
	curve := mathlib.Curves[p.Curve]
	rpp := &CSPRangeProofParams{
		BitLength:       bitLength,
		LeftGenerators:  make([]*mathlib.G1, bitLength+1),
		RightGenerators: make([]*mathlib.G1, bitLength+1),
	}
	for i := range bitLength + 1 {
		rpp.LeftGenerators[i] = curve.HashToG1([]byte(label + "CSPRangeProof.L." + strconv.FormatUint(i, 10)))
		rpp.RightGenerators[i] = curve.HashToG1([]byte(label + "CSPRangeProof.R." + strconv.FormatUint(i, 10)))
	}

	return rpp
}

func equalG1Slices(got, want []*mathlib.G1) bool {
	if len(got) != len(want) {
		return false
	}
	for i := range got {
		if got[i] == nil || !got[i].Equals(want[i]) {
			return false
		}
	}

	return true
}

func (p *PublicParams) GeneratePedersenParameters() error {
	p.resetHash()
	p.PedersenGenerators = p.derivePedersenGenerators(p.generatorLabel())

	return nil
}

func (p *PublicParams) GenerateRangeProofParameters(bitLength uint64) error {
	p.resetHash()
	p.RangeProofParams = p.deriveRangeProofParams(p.generatorLabel(), bitLength)

	return nil
}

func (p *PublicParams) GenerateCSPRangeProofParameters(bitLength uint64) error {
	p.resetHash()
	p.CSPRangeProofParams = p.deriveCSPRangeProofParams(p.generatorLabel(), bitLength)

	return nil
}

func (p *PublicParams) AddAuditor(auditor driver.Identity) {
	p.resetHash()
	p.AuditorIDs = append(p.AuditorIDs, auditor)
}

func (p *PublicParams) AddIssuer(id driver.Identity) {
	p.resetHash()
	p.IssuerIDs = append(p.IssuerIDs, id)
}

// SetIssuers sets the issuers to the passed identities
func (p *PublicParams) SetIssuers(ids []driver.Identity) {
	p.resetHash()
	p.IssuerIDs = ids
}

// SetAuditors sets the auditors to the passed identities.
// zkatdlog supports a list of auditors, so an empty or nil slice simply clears it.
// It always returns a nil error; the signature matches the shared setter contract.
func (p *PublicParams) SetAuditors(ids []driver.Identity) error {
	p.resetHash()
	p.AuditorIDs = ids

	return nil
}

// Hash returns the hash of these public parameters. It does not seed the
// Fiat–Shamir transcripts of the proofs: ZKHash does.
//
// For parameters loaded with Deserialize (NewPublicParamsFromBytes), it is
// sha256 of the raw bytes they were loaded from, the same value as the public
// parameters manager's PublicParamsHash. It is never re-serialized, because
// re-serializing is costly and need not reproduce the published bytes (for
// example, ExtraData is a protobuf map, whose encoding order is not fixed).
//
// For parameters built in memory (Setup, NewWith), it is sha256 of their
// encoding, computed on the first call and cached. It is the encoding Serialize
// returns, without the validation: the hash identifies the parameters' content,
// and whether they are valid is checked where they are loaded or published. AddAuditor, AddIssuer, SetIssuers,
// SetAuditors and the Generate*Parameters methods clear the cache. Assigning
// fields directly does not, so do not change the parameters that way after Hash
// is first called.
//
// Hash is safe for concurrent use. The returned slice is a copy.
func (p *PublicParams) Hash() (driver.PPHash, error) {
	if h := p.hash.Load(); h != nil {
		return driver.PPHash(bytes.Clone(*h)), nil
	}
	raw, err := p.serialize()
	if err != nil {
		return nil, errors.WithMessagef(err, "failed to serialize public params")
	}
	sum := sha256.Sum256(raw)
	h := sum[:]
	// Keep the first value if another goroutine computed it concurrently.
	p.hash.CompareAndSwap(nil, &h)

	return driver.PPHash(bytes.Clone(h)), nil
}

// setHash records h as the value returned by Hash.
func (p *PublicParams) setHash(h []byte) {
	p.hash.Store(&h)
}

// resetHash clears the cached Hash, so the next call recomputes it.
func (p *PublicParams) resetHash() {
	p.hash.Store(nil)
}

// zkHashDomain is the domain separator of the hash returned by ZKHash.
const zkHashDomain = "zkatdlog/nogh/v1/pp-zk-v1"

// ZKHash returns the hash that binds zkatdlog proofs to these public parameters. It
// seeds every Fiat–Shamir root transcript (fiatshamir.NewSystemTranscript).
//
// It covers only the components the zero-knowledge proofs use: the curve, the
// Pedersen generators and the range-proof parameters. Issuers, auditors, the
// idemix keys, the quantity precision and ExtraData are not covered, so changing
// them does not invalidate proofs. It is therefore not the hash of the serialized
// parameters (see Hash).
//
// It is computed from the fields on every call and does not validate them.
func (p *PublicParams) ZKHash() ([]byte, error) {
	buf := appendField(nil, []byte(zkHashDomain))
	buf = appendField(buf, binary.BigEndian.AppendUint64(nil, uint64(p.Curve))) // #nosec G115 -- a curve ID
	buf, err := appendPoints(buf, p.PedersenGenerators)
	if err != nil {
		return nil, errors.WithMessagef(err, "invalid pedersen generators")
	}
	if rpp := p.RangeProofParams; rpp != nil {
		buf = appendField(buf, []byte("bulletproof"))
		for _, gens := range [][]*mathlib.G1{rpp.LeftGenerators, rpp.RightGenerators, {rpp.P, rpp.Q}} {
			if buf, err = appendPoints(buf, gens); err != nil {
				return nil, errors.WithMessagef(err, "invalid range proof parameters")
			}
		}
		buf = appendField(buf, binary.BigEndian.AppendUint64(nil, rpp.BitLength))
		buf = appendField(buf, binary.BigEndian.AppendUint64(nil, rpp.NumberOfRounds))
	}
	if cpp := p.CSPRangeProofParams; cpp != nil {
		buf = appendField(buf, []byte("csp"))
		for _, gens := range [][]*mathlib.G1{cpp.LeftGenerators, cpp.RightGenerators} {
			if buf, err = appendPoints(buf, gens); err != nil {
				return nil, errors.WithMessagef(err, "invalid csp range proof parameters")
			}
		}
		buf = appendField(buf, binary.BigEndian.AppendUint64(nil, cpp.BitLength))
	}
	sum := sha256.Sum256(buf)

	return sum[:], nil
}

// appendField appends the 8-byte big-endian length of b, then b, so consecutive
// fields never encode ambiguously.
func appendField(dst, b []byte) []byte {
	dst = binary.BigEndian.AppendUint64(dst, uint64(len(b))) // #nosec G115 -- a slice length

	return append(dst, b...)
}

// appendPoints appends the number of points, then each point as a field. It fails on a nil point.
func appendPoints(dst []byte, points []*mathlib.G1) ([]byte, error) {
	dst = appendField(dst, binary.BigEndian.AppendUint64(nil, uint64(len(points)))) // #nosec G115 -- a slice length
	for i, g := range points {
		if g == nil {
			return nil, errors.Errorf("nil generator at index %d", i)
		}
		dst = appendField(dst, g.Bytes())
	}

	return dst, nil
}

// ComputeHash returns sha256 of a fresh serialization of the public parameters.
// It re-serializes on every call; to identify the parameters, use Hash.
func (p *PublicParams) ComputeHash() ([]byte, error) {
	suite, err := hashsuite.FromID(p.HashID)
	if err != nil {
		return nil, errors.Wrapf(err, "invalid public parameters, hash id [%d]", p.HashID)
	}
	raw, err := p.Bytes()
	if err != nil {
		return nil, errors.WithMessagef(err, "failed to serialize public params")
	}
	hash := suite.New()
	n, err := hash.Write(raw)
	if n != len(raw) {
		return nil, errors.New("failed to hash public parameters")
	}
	if err != nil {
		return nil, errors.Wrap(err, "failed to hash public parameters")
	}

	return hash.Sum(nil), nil
}

// ComputeMaxTokenValue returns the largest value that can be committed to under the
// configured range-proof parameters. It is a pure computation: it does not mutate p.
func (p *PublicParams) ComputeMaxTokenValue() uint64 {
	if p.RangeProofParams != nil {
		return 1<<p.RangeProofParams.BitLength - 1
	}
	if p.CSPRangeProofParams != nil {
		return 1<<p.CSPRangeProofParams.BitLength - 1
	}

	return 0
}

func (p *PublicParams) String() string {
	res, err := json.MarshalIndent(p, " ", "  ")
	if err != nil {
		return err.Error()
	}

	return string(res)
}

// validateIdemixIssuerPublicKeys checks that every idemix issuer public key is present,
// non-empty, and uses a supported curve.
func (p *PublicParams) validateIdemixIssuerPublicKeys() error {
	for _, issuer := range p.IdemixIssuerPublicKeys {
		if issuer == nil {
			return errors.Errorf("invalid idemix issuer public key, it is nil")
		}
		if len(issuer.PublicKey) == 0 {
			return errors.Errorf("expected idemix issuer public key to be non-empty")
		}
		if int(issuer.Curve) > len(mathlib.Curves)-1 {
			return errors.Errorf("invalid public parameters: invalid idemix curveID [%d > %d]", int(p.Curve), len(mathlib.Curves)-1)
		}
	}

	return nil
}

// validateRangeProofParams checks p.RangeProofParams, if set: supported bit length, internal
// validity, and that it matches p.QuantityPrecision.
func (p *PublicParams) validateRangeProofParams() error {
	if p.RangeProofParams == nil {
		return nil
	}
	bitLength := p.RangeProofParams.BitLength
	supportedPrecisions := collections.NewSet(SupportedPrecisions...)
	if !supportedPrecisions.Contains(bitLength) {
		return errors.Errorf("invalid bit length [%d], should be one of [%v]", bitLength, supportedPrecisions.ToSlice())
	}
	if err := p.RangeProofParams.Validate(p.Curve); err != nil {
		return errors.Wrap(err, "invalid public parameters")
	}
	if p.QuantityPrecision != p.RangeProofParams.BitLength {
		return errors.Errorf("invalid public parameters: quantity precision should be [%d] instead it is [%d]", p.RangeProofParams.BitLength, p.QuantityPrecision)
	}

	return nil
}

// validateCSPRangeProofParams checks p.CSPRangeProofParams, if set: supported bit length,
// internal validity, and that it matches p.QuantityPrecision.
func (p *PublicParams) validateCSPRangeProofParams() error {
	if p.CSPRangeProofParams == nil {
		return nil
	}
	bitLength := p.CSPRangeProofParams.BitLength
	supportedPrecisions := collections.NewSet(SupportedPrecisions...)
	if !supportedPrecisions.Contains(bitLength) {
		return errors.Errorf("invalid bit length [%d], should be one of [%v]", bitLength, supportedPrecisions.ToSlice())
	}
	if err := p.CSPRangeProofParams.Validate(p.Curve); err != nil {
		return errors.Wrap(err, "invalid public parameters")
	}
	if p.QuantityPrecision != p.CSPRangeProofParams.BitLength {
		return errors.Errorf("invalid public parameters: quantity precision should be [%d] instead it is [%d]", p.CSPRangeProofParams.BitLength, p.QuantityPrecision)
	}

	return nil
}

// Validate validates the public parameters.
// The list of issuers can be empty meaning that anyone can create tokens.
func (p *PublicParams) Validate() error {
	if int(p.Curve) > len(mathlib.Curves)-1 {
		return errors.Errorf("invalid public parameters: invalid curveID [%d > %d]", int(p.Curve), len(mathlib.Curves)-1)
	}
	if len(p.IdemixIssuerPublicKeys) == 0 {
		return errors.Errorf("expected at least one idemix issuer public key, found [%d]", len(p.IdemixIssuerPublicKeys))
	}

	if err := p.validateIdemixIssuerPublicKeys(); err != nil {
		return err
	}
	if err := validateGeneratorDomain(p.GeneratorDomain); err != nil {
		return err
	}
	if _, err := hashsuite.FromID(p.HashID); err != nil {
		return errors.Wrapf(err, "invalid public parameters, hash id [%d]", p.HashID)
	}
	if err := math.CheckElements(p.PedersenGenerators, p.Curve, 3); err != nil {
		return errors.Wrapf(err, "invalid pedersen generators")
	}

	if p.RangeProofParams == nil && p.CSPRangeProofParams == nil {
		return errors.New("invalid public parameters: nil range proof parameters")
	}

	if err := p.validateRangeProofParams(); err != nil {
		return err
	}
	if err := p.validateCSPRangeProofParams(); err != nil {
		return err
	}
	if err := p.checkGenerators(); err != nil {
		return err
	}

	maxToken := p.ComputeMaxTokenValue()
	if maxToken != p.MaxToken {
		return errors.Errorf("invalid max token, [%d]!=[%d]", maxToken, p.MaxToken)
	}

	return nil
}

// checkGenerators checks the generators only when the issuer declares a GeneratorDomain: they must
// then derive from it, so that no party knows a discrete-log relation among them. Without a
// GeneratorDomain the generators are accepted as they are: choosing them is the issuer's responsibility.
func (p *PublicParams) checkGenerators() error {
	if p.GeneratorDomain == "" {
		return nil
	}

	return p.checkDerivedGenerators(p.generatorLabel())
}

// checkDerivedGenerators compares every present generator group against the derivation from label.
// The sizes of the derived vectors come from the bit lengths of the parameters, which are
// untrusted. The caller must have checked them first: validateRangeProofParams and
// validateCSPRangeProofParams restrict them to SupportedPrecisions.
func (p *PublicParams) checkDerivedGenerators(label string) error {
	if !equalG1Slices(p.PedersenGenerators, p.derivePedersenGenerators(label)) {
		return errors.New("invalid pedersen generators: they do not match the publicly derived generators")
	}
	if got := p.RangeProofParams; got != nil {
		want := p.deriveRangeProofParams(label, got.BitLength)
		if got.NumberOfRounds != want.NumberOfRounds ||
			got.P == nil || !got.P.Equals(want.P) ||
			got.Q == nil || !got.Q.Equals(want.Q) ||
			!equalG1Slices(got.LeftGenerators, want.LeftGenerators) ||
			!equalG1Slices(got.RightGenerators, want.RightGenerators) {
			return errors.New("invalid range proof generators: they do not match the publicly derived generators")
		}
	}
	if got := p.CSPRangeProofParams; got != nil {
		want := p.deriveCSPRangeProofParams(label, got.BitLength)
		if !equalG1Slices(got.LeftGenerators, want.LeftGenerators) ||
			!equalG1Slices(got.RightGenerators, want.RightGenerators) {
			return errors.New("invalid csp range proof generators: they do not match the publicly derived generators")
		}
	}

	return nil
}

// ValidateForDeployment checks configuration choices that are technically valid
// but may indicate a misconfiguration. It does not change the behaviour of
// Validate(); empty IssuerIDs remain permitted (open-policy mode).
//
// Returns a non-nil error if the public parameters appear to be in open-policy
// mode (IssuerIDs is empty), so that callers can surface an explicit warning at
// deployment time instead of silently operating in a mode where any identity
// can mint or redeem tokens.
//
// See FA-1 in the security analysis for the rationale.
func (p *PublicParams) ValidateForDeployment() error {
	if len(p.IssuerIDs) == 0 {
		return errors.New("open-policy mode: IssuerIDs is empty — any identity can issue and redeem tokens; populate IssuerIDs to restrict minting and redemption")
	}

	return nil
}

func (p *PublicParams) Extras() driver.Extras {
	return p.ExtraData
}

func (p *PublicParams) BitLength() uint64 {
	if p.RangeProofParams != nil {
		return p.RangeProofParams.BitLength
	}

	return p.CSPRangeProofParams.BitLength
}

// SupportsRangeProofType reports whether the params sub-struct required by
// proofType is populated. Both sub-structs may be present simultaneously (e.g.
// during a range-proof-algorithm migration), so this is a per-type availability
// check rather than a single-value getter.
func (p *PublicParams) SupportsRangeProofType(proofType rp.ProofType) bool {
	switch proofType {
	case rp.RangeProofType:
		return p.RangeProofParams != nil
	case rp.CSPRangeProofType:
		return p.CSPRangeProofParams != nil
	default:
		return false
	}
}

func log2(x uint64) uint64 {
	if x == 0 {
		return 0
	}

	return uint64(bits.Len64(x)) - 1 //nolint:gosec
}
