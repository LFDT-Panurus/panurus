/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package v1_test

import (
	"context"
	"sync/atomic"
	"testing"

	math "github.com/IBM/mathlib"
	"github.com/LFDT-Panurus/panurus/internal/mock"
	"github.com/LFDT-Panurus/panurus/token/core/common"
	v1 "github.com/LFDT-Panurus/panurus/token/core/zkatdlog/nogh/v1"
	"github.com/LFDT-Panurus/panurus/token/core/zkatdlog/nogh/v1/crypto/rp"
	"github.com/LFDT-Panurus/panurus/token/core/zkatdlog/nogh/v1/setup"
	zktoken "github.com/LFDT-Panurus/panurus/token/core/zkatdlog/nogh/v1/token"
	"github.com/LFDT-Panurus/panurus/token/core/zkatdlog/nogh/v1/transfer"
	"github.com/LFDT-Panurus/panurus/token/driver"
	"github.com/LFDT-Panurus/panurus/token/driver/protos-go/v1/request"
	"github.com/LFDT-Panurus/panurus/token/services/logging"
	"github.com/LFDT-Panurus/panurus/token/token"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/trace/noop"
)

type zkatCountingQueryEngine struct {
	mock.QueryEngine
	lookups atomic.Int32
}

func (q *zkatCountingQueryEngine) ListAuditTokens(ctx context.Context, ids ...*token.ID) ([]*token.Token, error) {
	q.lookups.Add(1)

	return q.QueryEngine.ListAuditTokens(ctx, ids...)
}

type zkatPublicParamsManager struct {
	*mock.PublicParamsManager
	pp *setup.PublicParams
}

func (m *zkatPublicParamsManager) PublicParams() *setup.PublicParams {
	return m.pp
}

// TestAuditorCheck_ForgedMetadataTokenID checks that the zkatdlog auditor rejects a metadata
// token ID that differs from the action input before it reads the vault with that ID.
func TestAuditorCheck_ForgedMetadataTokenID(t *testing.T) {
	realID := &token.ID{TxId: "tx-real", Index: 0}
	forgedID := &token.ID{TxId: "tx-forged", Index: 3}

	newCase := func(t *testing.T, metaID *token.ID) (*v1.AuditorService, *zkatCountingQueryEngine, *driver.TokenRequest, *driver.TokenRequestMetadata) {
		t.Helper()

		curve := math.Curves[math.BN254]
		g := curve.GenG1
		pp := &setup.PublicParams{
			Curve:              math.BN254,
			PedersenGenerators: []*math.G1{g, g, g},
			RangeProofParams:   &setup.RangeProofParams{BitLength: 64},
		}
		ppm := &mock.PublicParamsManager{}
		ppm.PublicParametersReturns(pp)
		qe := &zkatCountingQueryEngine{}
		qe.ListAuditTokensReturns([]*token.Token{{Owner: []byte("alice"), Type: "ABC", Quantity: "0xa"}}, nil)

		as := v1.NewAuditorService(
			logging.MustGetLogger("test"),
			&zkatPublicParamsManager{PublicParamsManager: ppm, pp: pp},
			&mock.Deserializer{},
			qe,
			noop.NewTracerProvider(),
			common.DefaultAuditRetryConfig(),
		)

		raw, err := (&transfer.Action{
			Inputs: []*transfer.ActionInput{{
				ID:    realID,
				Token: &zktoken.Token{Owner: []byte("alice"), Data: g},
			}},
			Outputs:   []*zktoken.Token{{Owner: []byte("bob"), Data: g}},
			Proof:     []byte("proof"),
			ProofType: rp.RangeProofType,
		}).Serialize()
		require.NoError(t, err)

		req := &driver.TokenRequest{Actions: []*driver.TypedAction{{Type: request.ActionType_ACTION_TYPE_TRANSFER, Raw: raw}}}
		md := &driver.TokenRequestMetadata{Actions: []*driver.ActionMetadataEntry{{
			TransferMetadata: &driver.TransferMetadata{
				Inputs:  []*driver.TransferInputMetadata{{TokenID: metaID, Senders: []*driver.AuditableIdentity{{Identity: []byte("alice")}}}},
				Outputs: []*driver.TransferOutputMetadata{{}},
			},
		}}}

		return as, qe, req, md
	}

	t.Run("forged ID is rejected without a vault lookup", func(t *testing.T) {
		as, qe, req, md := newCase(t, forgedID)

		err := as.AuditorCheck(t.Context(), req, md, "anchor")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "token ID mismatch")
		assert.Zero(t, qe.lookups.Load(), "the vault must not be read with a forged ID")
	})

	t.Run("matching ID reaches the vault", func(t *testing.T) {
		as, qe, req, md := newCase(t, realID)

		// The check may still fail later; what matters is that the pre-check lets it through.
		err := as.AuditorCheck(t.Context(), req, md, "anchor")
		if err != nil {
			assert.NotContains(t, err.Error(), "token ID mismatch")
		}
		assert.Equal(t, int32(1), qe.lookups.Load())
	})
}
