/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package idemixnym

import (
	"bytes"
	"context"
	"encoding/json"

	tdriver "github.com/LFDT-Panurus/panurus/token/driver"
	idriver "github.com/LFDT-Panurus/panurus/token/services/identity/driver"
	"github.com/LFDT-Panurus/panurus/token/services/identity/idemix"
	"github.com/LFDT-Panurus/panurus/token/services/identity/idemixnym/nym"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"
)

const (
	IdentityType       = tdriver.IdemixNymIdentityType
	IdentityTypeString = tdriver.IdemixNymIdentityTypeString
)

//go:generate counterfeiter -o ../../../../internal/mock/token/services/identity/idemixnym/mock/identity_store_service.go -fake-name IdentityStoreService . IdentityStoreService
//go:generate counterfeiter -o identity_store_service_fake_test.go -fake-name FakeIdentityStoreService . IdentityStoreService

// IdentityStoreService gives access to the signer info bound to an identity.
type IdentityStoreService interface {
	// GetSignerInfo returns the signer info bound to the given identity
	GetSignerInfo(ctx context.Context, id []byte) ([]byte, error)
}

// KeyManager manages IdemixNym identities backed by an Idemix KeyManager and identity store.
type KeyManager struct {
	backend              *idemix.KeyManager
	identityStoreService IdentityStoreService
}

// NewKeyManager returns a new IdemixNym KeyManager.
func NewKeyManager(backend *idemix.KeyManager, identityStoreService IdentityStoreService) *KeyManager {
	return &KeyManager{
		backend:              backend,
		identityStoreService: identityStoreService,
	}
}

// DeserializeVerifier returns a pseudonym signature verifier bound to the given non-empty nym EID.
func (k *KeyManager) DeserializeVerifier(ctx context.Context, raw []byte) (tdriver.Verifier, error) {
	if len(raw) == 0 {
		return nil, errors.New("cannot deserialize verifier: empty nym EID")
	}

	return &nym.Verifier{
		NymEID: raw,
		Backed: k.backend.Deserializer,
	}, nil
}

// DeserializeSigner reconstructs a signer for the given IdemixNym identity.
func (k *KeyManager) DeserializeSigner(ctx context.Context, raw []byte) (tdriver.Signer, error) {
	auditInfo, err := k.signerInfo(ctx, raw)
	if err != nil {
		return nil, err
	}

	signer, err := k.backend.DeserializeSigner(ctx, auditInfo.IdemixSignature)
	if err != nil {
		return nil, errors.Wrap(err, "cannot deserialize signer, cannot create signer")
	}

	return &nym.Signer{
		Creator: auditInfo.IdemixSignature,
		Signer:  signer,
	}, nil
}

// DeserializeSignerNoProbe reconstructs a signer from the given raw bytes without running the
// backend's sign+verify probe. It still requires a matching Signers row (GetSignerInfo) for this
// nym, so it stays fail-closed against identities never registered locally; the probe it skips is
// the one that would otherwise distinguish this key manager from a wrong one, so callers MUST only
// invoke this once conf_id-based routing has already pinned this exact key manager.
func (k *KeyManager) DeserializeSignerNoProbe(ctx context.Context, raw []byte) (tdriver.Signer, error) {
	auditInfo, err := k.signerInfo(ctx, raw)
	if err != nil {
		return nil, err
	}

	signer, err := k.backend.DeserializeSignerNoProbe(ctx, auditInfo.IdemixSignature)
	if err != nil {
		return nil, errors.Wrap(err, "cannot deserialize signer, cannot create signer")
	}

	return &nym.Signer{
		Creator: auditInfo.IdemixSignature,
		Signer:  signer,
	}, nil
}

func (k *KeyManager) signerInfo(ctx context.Context, raw []byte) (*nym.AuditInfo, error) {
	signerInfoRaw, err := k.identityStoreService.GetSignerInfo(ctx, raw)
	if err != nil {
		return nil, errors.Wrapf(err, "failed to retrieve signer info")
	}
	if len(signerInfoRaw) == 0 {
		return nil, errors.Errorf("no signer info found for identity [%s]", tdriver.Identity(raw).UniqueID())
	}
	auditInfo, err := nym.DeserializeAuditInfo(signerInfoRaw)
	if err != nil {
		return nil, errors.Wrapf(err, "failed to deserialize audit info")
	}

	return auditInfo, nil
}

func (k *KeyManager) EnrollmentID() string {
	return k.backend.EnrollmentID()
}

func (k *KeyManager) IsRemote() bool {
	return k.backend.IsRemote()
}

func (k *KeyManager) Anonymous() bool {
	return k.backend.Anonymous()
}

func (k *KeyManager) IdentityType() idriver.IdentityType {
	return IdentityType
}

func (k *KeyManager) Identity(ctx context.Context, referenceAuditInfo []byte) (*idriver.IdentityDescriptor, error) {
	var backendAuditInfoRaw []byte
	if len(referenceAuditInfo) != 0 {
		// extract the embedded idemix audit info for the backend
		auditInfo, err := nym.DeserializeAuditInfo(referenceAuditInfo)
		if err != nil {
			return nil, errors.Wrapf(err, "failed to deserialize audit info")
		}
		backendAuditInfoRaw, err = auditInfo.AuditInfo.Bytes()
		if err != nil {
			return nil, errors.Wrapf(err, "failed to serialize audit info")
		}
	}

	descriptor, err := k.backend.Identity(ctx, backendAuditInfoRaw)
	if err != nil {
		return nil, err
	}

	// compile options and check for idemix
	ai, err := k.backend.DeserializeAuditInfo(ctx, descriptor.AuditInfo)
	if err != nil {
		return nil, err
	}

	auditInfo := &nym.AuditInfo{
		AuditInfo:       ai,
		IdemixSignature: descriptor.Identity,
	}
	auditInfoRaw, err := json.Marshal(auditInfo)
	if err != nil {
		return nil, errors.Wrap(err, "failed to marshal audit info")
	}

	return &idriver.IdentityDescriptor{
		// Commitment to the Enrollment ID is the new identity
		Identity:  ai.EidNymAuditData.Nym.Bytes(),
		AuditInfo: auditInfoRaw,
		Signer: &nym.Signer{
			Creator: descriptor.Identity,
			Signer:  descriptor.Signer,
		},
		SignerInfo: auditInfoRaw,
		Verifier: &nym.Verifier{
			NymEID: ai.EidNymAuditData.Nym.Bytes(),
			Backed: k.backend.Deserializer,
		},
		Ephemeral: false,
	}, nil
}

func (k *KeyManager) DeserializeAuditInfo(ctx context.Context, raw []byte) (*nym.AuditInfo, error) {
	ai, err := nym.DeserializeAuditInfo(raw)
	if err != nil {
		return nil, errors.Wrap(err, "failed to deserialize audit info")
	}
	ai.Csp = k.backend.Csp
	ai.IssuerPublicKey = k.backend.IssuerPublicKey
	ai.SchemaManager = k.backend.SchemaManager
	ai.Schema = k.backend.Schema

	return ai, nil
}

// DeserializeSigningIdentity deserializes a signing identity from the given raw bytes
func (k *KeyManager) DeserializeSigningIdentity(ctx context.Context, raw []byte) (tdriver.SigningIdentity, error) {
	signer, err := k.DeserializeSigner(ctx, raw)
	if err != nil {
		return nil, err
	}

	return &signerIdentity{
		id:     raw,
		signer: signer,
	}, nil
}

type signerIdentity struct {
	id     []byte
	signer tdriver.Signer
}

func (s *signerIdentity) Sign(raw []byte) ([]byte, error) {
	return s.signer.Sign(raw)
}

func (s *signerIdentity) Serialize() ([]byte, error) {
	return s.id, nil
}

// DeriveSigner returns a signer for the NymEID raw from the reference audit info auditInfo, such as
// one returned by CombinedReferenceAuditInfo. It fails if the key of this key manager does not
// open raw, so it never returns a signer for another NymEID.
func (k *KeyManager) DeriveSigner(ctx context.Context, raw []byte, auditInfo []byte) (tdriver.Signer, error) {
	if len(raw) == 0 || len(auditInfo) == 0 {
		return nil, errors.New("cannot derive signer: empty identity or audit info")
	}
	// check the enrollment ID first, so that other wallets do not compute an identity for nothing
	ai, err := nym.DeserializeAuditInfo(auditInfo)
	if err != nil {
		return nil, errors.Wrap(err, "cannot derive signer")
	}
	if ai.EnrollmentID() != k.EnrollmentID() {
		return nil, errors.New("cannot derive signer: the audit info has another enrollment ID")
	}
	descriptor, err := k.Identity(ctx, auditInfo)
	if err != nil {
		return nil, errors.Wrap(err, "cannot derive signer")
	}
	if !bytes.Equal(descriptor.Identity, raw) {
		return nil, errors.New("cannot derive signer: the audit info does not open the identity")
	}

	return descriptor.Signer, nil
}
