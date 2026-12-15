/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package v1_test

import (
	"context"
	"sync/atomic"
	"testing"

	"github.com/LFDT-Panurus/panurus/internal/mock"
	"github.com/LFDT-Panurus/panurus/token/core/common"
	v1 "github.com/LFDT-Panurus/panurus/token/core/fabtoken/v1"
	"github.com/LFDT-Panurus/panurus/token/core/fabtoken/v1/actions"
	"github.com/LFDT-Panurus/panurus/token/core/fabtoken/v1/setup"
	"github.com/LFDT-Panurus/panurus/token/driver"
	"github.com/LFDT-Panurus/panurus/token/driver/protos-go/v1/request"
	"github.com/LFDT-Panurus/panurus/token/services/logging"
	"github.com/LFDT-Panurus/panurus/token/services/utils"
	"github.com/LFDT-Panurus/panurus/token/token"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/trace/noop"
)

// countingQueryEngine counts the audit token lookups.
type countingQueryEngine struct {
	mockQueryEngine
	lookups atomic.Int32
}

func (q *countingQueryEngine) ListAuditTokens(ctx context.Context, ids ...*token.ID) ([]*token.Token, error) {
	q.lookups.Add(1)

	return q.mockQueryEngine.ListAuditTokens(ctx, ids...)
}

// TestAuditorCheck_ForgedMetadataTokenID checks that the auditor rejects a metadata token ID
// that differs from the action input before it reads the vault with that ID.
func TestAuditorCheck_ForgedMetadataTokenID(t *testing.T) {
	realID := &token.ID{TxId: "tx-real", Index: 0}
	forgedID := &token.ID{TxId: "tx-forged", Index: 3}

	newCase := func(t *testing.T, metaID *token.ID) (*v1.AuditorService, *countingQueryEngine, *driver.TokenRequest, *driver.TokenRequestMetadata) {
		t.Helper()

		ppm := &mock.PublicParamsManager{}
		ppm.PublicParametersReturns(&setup.PublicParams{QuantityPrecision: 64})
		qe := &countingQueryEngine{}
		as := v1.NewAuditorService(
			logging.MustGetLogger("test"),
			&mockAuditorPublicParamsManager{PublicParamsManager: ppm},
			&mockDeserializer{},
			qe,
			noop.NewTracerProvider(),
			common.DefaultAuditRetryConfig(),
			utils.DefaultResourceLimits(),
		)

		quantity := token.NewQuantityFromUInt64(10).Hex()
		raw, err := (&actions.TransferAction{
			Inputs: []*actions.TransferActionInput{{
				ID:    realID,
				Input: &actions.Output{Owner: []byte("alice"), Type: "ABC", Quantity: quantity},
			}},
			Outputs: []*actions.Output{{Owner: []byte("bob"), Type: "ABC", Quantity: quantity}},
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
