/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package audit_test

import (
	"os"
	"testing"

	"github.com/IBM/idemix/bccsp/types"
	math "github.com/IBM/mathlib"
	"github.com/LFDT-Panurus/panurus/internal/mock/token/services/identity/idemixnym/mock"
	"github.com/LFDT-Panurus/panurus/token/core/zkatdlog/nogh/v1/audit"
	zkatdlog "github.com/LFDT-Panurus/panurus/token/core/zkatdlog/nogh/v1/driver"
	v1 "github.com/LFDT-Panurus/panurus/token/core/zkatdlog/nogh/v1/setup"
	"github.com/LFDT-Panurus/panurus/token/core/zkatdlog/nogh/v1/token"
	"github.com/LFDT-Panurus/panurus/token/core/zkatdlog/nogh/v1/transfer"
	"github.com/LFDT-Panurus/panurus/token/core/zkatdlog/nogh/v1/validator"
	"github.com/LFDT-Panurus/panurus/token/driver"
	"github.com/LFDT-Panurus/panurus/token/driver/protos-go/v1/request"
	"github.com/LFDT-Panurus/panurus/token/services/identity"
	"github.com/LFDT-Panurus/panurus/token/services/identity/idemix"
	"github.com/LFDT-Panurus/panurus/token/services/identity/idemix/crypto"
	"github.com/LFDT-Panurus/panurus/token/services/identity/idemixnym"
	"github.com/LFDT-Panurus/panurus/token/services/logging"
	kvs2 "github.com/LFDT-Panurus/panurus/token/services/storage/db/kvs"
	"github.com/LFDT-Panurus/panurus/token/services/utils"
	token3 "github.com/LFDT-Panurus/panurus/token/token"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/trace/noop"
)

const multiIssuerIdemixTestdata = "../../../../../services/identity/idemix/testdata/"

func newAuditNymIdentity(t *testing.T, dir string, curveID math.CurveID) (driver.Identity, []byte, driver.Signer) {
	t.Helper()
	conf, err := crypto.NewConfig(multiIssuerIdemixTestdata + dir)
	require.NoError(t, err)
	kvs, err := kvs2.NewInMemory()
	require.NoError(t, err)
	ks, err := crypto.NewKeyStore(curveID, kvs2.Keystore(kvs))
	require.NoError(t, err)
	csp, err := crypto.NewBCCSP(ks, curveID)
	require.NoError(t, err)
	backend, err := idemix.NewKeyManager(conf, types.EidNymRhNym, csp)
	require.NoError(t, err)
	km := idemixnym.NewKeyManager(backend, &mock.IdentityStoreService{})

	desc, err := km.Identity(t.Context(), nil)
	require.NoError(t, err)
	owner, err := identity.WrapWithType(idemixnym.IdentityType, desc.Identity)
	require.NoError(t, err)

	return owner, desc.AuditInfo, desc.Signer
}

func TestMultiIdemixIssuerTransferValidateAndAudit(t *testing.T) {
	ipkA, err := os.ReadFile(multiIssuerIdemixTestdata + "bls12_381_bbs/idemix/msp/IssuerPublicKey")
	require.NoError(t, err)
	ipkB, err := os.ReadFile(multiIssuerIdemixTestdata + "bls12_381_bbs_gurvy/idemix/msp/IssuerPublicKey")
	require.NoError(t, err)

	// Issuer B is at index 1 (not index 0): both validator signature verification
	// and auditor identity matching must accept credentials issued by Issuer B.
	pp, err := v1.Setup(32, ipkA, math.BLS12_381_BBS_GURVY)
	require.NoError(t, err)
	pp.IdemixIssuerPublicKeys = append(pp.IdemixIssuerPublicKeys, &v1.IdemixIssuerPublicKey{
		PublicKey: ipkB,
		Curve:     math.BLS12_381_BBS_GURVY,
	})
	require.NoError(t, pp.Validate())

	deserializer, err := zkatdlog.NewDeserializer(pp)
	require.NoError(t, err)

	// Sender belongs to Issuer B (index 1); recipients belong to Issuer A (index 0) and Issuer B (index 1).
	senderOwner, senderAuditInfo, senderSigner := newAuditNymIdentity(t, "bls12_381_bbs_gurvy/idemix", math.BLS12_381_BBS_GURVY)
	recipAOwner, recipAAuditInfo, _ := newAuditNymIdentity(t, "bls12_381_bbs/idemix", math.BLS12_381_BBS_GURVY)
	recipBOwner, recipBAuditInfo, _ := newAuditNymIdentity(t, "bls12_381_bbs_gurvy/idemix2", math.BLS12_381_BBS_GURVY)

	inputs, tokenInfos := createInputs(t, pp, senderOwner)
	tokenIDs := []*token3.ID{{TxId: "0"}, {TxId: "1"}}
	sender, err := transfer.NewSender([]driver.Signer{senderSigner, senderSigner}, inputs, tokenIDs, tokenInfos, pp)
	require.NoError(t, err)
	transferAction, outMetas, err := sender.GenerateZKTransfer(t.Context(), []uint64{40, 20}, [][]byte{recipAOwner, recipBOwner})
	require.NoError(t, err)

	rawAction, err := transferAction.Serialize()
	require.NoError(t, err)
	anchor := driver.TokenRequestAnchor("multi-issuer-tx-1")
	tr := &driver.TokenRequest{
		Actions: []*driver.TypedAction{{Type: request.ActionType_ACTION_TYPE_TRANSFER, Raw: rawAction}},
	}
	msgToSign, err := tr.MarshalToMessageToSign([]byte(anchor))
	require.NoError(t, err)
	sig0, err := senderSigner.Sign(msgToSign)
	require.NoError(t, err)
	sig1, err := senderSigner.Sign(msgToSign)
	require.NoError(t, err)
	tr.Signatures = []*driver.RequestSignature{
		{Action: &driver.ActionSignature{ActionID: 0, Signature: sig0}},
		{Action: &driver.ActionSignature{ActionID: 0, Signature: sig1}},
	}

	// 1. Validator accepts the signed transfer from Issuer B's holder.
	rawTR, err := tr.Bytes()
	require.NoError(t, err)
	val := validator.New(logging.MustGetLogger(), pp, deserializer, utils.DefaultResourceLimits(), nil, nil, nil)
	actions, _, err := val.VerifyTokenRequestFromRaw(t.Context(), nil, anchor, rawTR)
	require.NoError(t, err)
	require.Len(t, actions, 1)

	// Tampered signature must still be rejected.
	badTR := &driver.TokenRequest{
		Actions: tr.Actions,
		Signatures: []*driver.RequestSignature{
			{Action: &driver.ActionSignature{ActionID: 0, Signature: sig0}},
			{Action: &driver.ActionSignature{ActionID: 0, Signature: []byte("invalid-signature")}},
		},
	}
	rawBadTR, err := badTR.Bytes()
	require.NoError(t, err)
	_, _, err = val.VerifyTokenRequestFromRaw(t.Context(), nil, anchor, rawBadTR)
	require.Error(t, err)

	// 2. Auditor verifies the sender (Issuer B) and both recipients (Issuer A & Issuer B).
	metadata := &driver.TransferMetadata{}
	for i := range len(transferAction.Inputs) {
		metadata.Inputs = append(metadata.Inputs, &driver.TransferInputMetadata{
			TokenID: tokenIDs[i],
			Senders: []*driver.AuditableIdentity{{
				Identity:  transferAction.Inputs[i].Token.Owner,
				AuditInfo: senderAuditInfo,
			}},
		})
	}
	recipAuditInfos := [][]byte{recipAAuditInfo, recipBAuditInfo}
	for i := range len(transferAction.Outputs) {
		marshalledMeta, err := outMetas[i].Serialize()
		require.NoError(t, err)
		metadata.Outputs = append(metadata.Outputs, &driver.TransferOutputMetadata{
			OutputMetadata:  marshalledMeta,
			OutputAuditInfo: recipAuditInfos[i],
			Receivers: []*driver.AuditableIdentity{{
				Identity:  transferAction.Outputs[i].Owner,
				AuditInfo: recipAuditInfos[i],
			}},
		})
	}

	auditor := audit.NewAuditorWrapper(
		logging.MustGetLogger(),
		&noop.Tracer{},
		deserializer,
		pp.PedersenGenerators,
		math.Curves[pp.Curve],
		64,
		nil,
	)
	auditTokens := buildAuditTokensFromInputs(t, metadata, [][]*token.Token{inputs})
	err = auditor.Check(
		t.Context(),
		tr,
		&driver.TokenRequestMetadata{Actions: []*driver.ActionMetadataEntry{{ActionID: 0, TransferMetadata: metadata}}},
		anchor,
		auditTokens,
	)
	require.NoError(t, err)

	// Swapping recipient audit info across issuers must be rejected by the auditor.
	metadata.Outputs[0].OutputAuditInfo, metadata.Outputs[1].OutputAuditInfo =
		metadata.Outputs[1].OutputAuditInfo, metadata.Outputs[0].OutputAuditInfo
	err = auditor.Check(
		t.Context(),
		tr,
		&driver.TokenRequestMetadata{Actions: []*driver.ActionMetadataEntry{{ActionID: 0, TransferMetadata: metadata}}},
		anchor,
		auditTokens,
	)
	require.Error(t, err)
}
