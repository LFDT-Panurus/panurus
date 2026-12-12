/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package common

import (
	"context"
	"testing"
	"time"

	dmock "github.com/LFDT-Panurus/panurus/internal/mock"
	"github.com/LFDT-Panurus/panurus/token/driver"
	"github.com/LFDT-Panurus/panurus/token/driver/protos-go/v1/request"
	"github.com/LFDT-Panurus/panurus/token/services/interop/htlc"
	"github.com/LFDT-Panurus/panurus/token/services/logging"
	"github.com/LFDT-Panurus/panurus/token/services/utils"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestValidatorWithValidationTime(t *testing.T) {
	t.Parallel()

	pinned := time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC)
	v := &Validator[driver.PublicParameters, driver.Input, driver.TransferAction, driver.IssueAction, driver.Deserializer]{}

	// The wall clock by default.
	before := time.Now()
	got, ok := htlc.ValidationTimeFrom(v.withValidationTime(t.Context()))
	require.True(t, ok)
	assert.False(t, got.Before(before))

	// The injected clock, read once.
	calls := 0
	v.SetClock(func() time.Time {
		calls++

		return pinned
	})
	got, ok = htlc.ValidationTimeFrom(v.withValidationTime(t.Context()))
	require.True(t, ok)
	assert.Equal(t, pinned, got)
	assert.Equal(t, 1, calls)

	// A time the caller already pinned wins over the validator's clock.
	callerTime := pinned.Add(time.Hour)
	got, _ = htlc.ValidationTimeFrom(v.withValidationTime(htlc.WithValidationTime(t.Context(), callerTime)))
	assert.Equal(t, callerTime, got)
	assert.Equal(t, 1, calls)
}

func TestValidatorVerifyTokenRequest_ReadsClockOnceAcrossStages(t *testing.T) {
	t.Parallel()

	firstInstant := time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC)
	secondInstant := firstInstant.Add(2 * time.Hour)

	newTestValidator := func(clock func() time.Time, observed *[]time.Time) *Validator[driver.PublicParameters, driver.Input, driver.TransferAction, driver.IssueAction, driver.Deserializer] {
		ad := &dmock.ActionDeserializer[driver.TransferAction, driver.IssueAction]{}
		ad.DeserializeActionsReturns(nil, []driver.TransferAction{&dmock.TransferAction{}}, nil)

		record := func(c context.Context) error {
			got, ok := htlc.ValidationTimeFrom(c)
			require.True(t, ok, "validation time must be pinned on context")
			*observed = append(*observed, got)

			return nil
		}

		v := NewValidator[driver.PublicParameters, driver.Input, driver.TransferAction, driver.IssueAction, driver.Deserializer](
			logging.MustGetLogger(),
			nil,
			nil,
			utils.DefaultResourceLimits(),
			ad,
			[]ValidateTransferFunc[driver.PublicParameters, driver.Input, driver.TransferAction, driver.IssueAction, driver.Deserializer]{
				func(c context.Context, _ *Context[driver.PublicParameters, driver.Input, driver.TransferAction, driver.IssueAction, driver.Deserializer]) error {
					return record(c)
				},
				func(c context.Context, _ *Context[driver.PublicParameters, driver.Input, driver.TransferAction, driver.IssueAction, driver.Deserializer]) error {
					return record(c)
				},
			},
			nil,
			[]ValidateAuditingFunc[driver.PublicParameters, driver.Input, driver.TransferAction, driver.IssueAction, driver.Deserializer]{
				func(c context.Context, _ *Context[driver.PublicParameters, driver.Input, driver.TransferAction, driver.IssueAction, driver.Deserializer]) error {
					return record(c)
				},
			},
		)
		v.SetClock(clock)

		return v
	}

	t.Run("VerifyTokenRequest", func(t *testing.T) {
		t.Parallel()
		calls := 0
		var observed []time.Time
		v := newTestValidator(func() time.Time {
			calls++
			if calls == 1 {
				return firstInstant
			}

			return secondInstant
		}, &observed)

		tr := &driver.TokenRequest{
			Version: driver.ProtocolV1,
			Actions: []*driver.TypedAction{{Type: request.ActionType_ACTION_TYPE_TRANSFER, Raw: []byte("tx")}},
		}
		_, _, err := v.VerifyTokenRequest(t.Context(), nil, nil, "anchor", tr, nil)
		require.NoError(t, err)
		assert.Equal(t, 1, calls, "clock must be read exactly once per request")
		assert.Equal(t, []time.Time{firstInstant, firstInstant, firstInstant}, observed)
	})

	t.Run("VerifyTokenRequestFromRaw", func(t *testing.T) {
		t.Parallel()
		calls := 0
		var observed []time.Time
		v := newTestValidator(func() time.Time {
			calls++
			if calls == 1 {
				return firstInstant
			}

			return secondInstant
		}, &observed)

		tr := &driver.TokenRequest{
			Version: driver.ProtocolV1,
			Actions: []*driver.TypedAction{{Type: request.ActionType_ACTION_TYPE_TRANSFER, Raw: []byte("tx")}},
		}
		raw, err := tr.Bytes()
		require.NoError(t, err)

		_, _, err = v.VerifyTokenRequestFromRaw(t.Context(), nil, "anchor", raw)
		require.NoError(t, err)
		assert.Equal(t, 1, calls, "clock must be read exactly once per raw request")
		assert.Equal(t, []time.Time{firstInstant, firstInstant, firstInstant}, observed)
	})

	t.Run("VerifyTransfer direct call", func(t *testing.T) {
		t.Parallel()
		calls := 0
		var observed []time.Time
		v := newTestValidator(func() time.Time {
			calls++
			if calls == 1 {
				return firstInstant
			}

			return secondInstant
		}, &observed)

		err := v.VerifyTransfer(t.Context(), "anchor", nil, &dmock.TransferAction{}, nil, nil, nil)
		require.NoError(t, err)
		assert.Equal(t, 1, calls, "clock must be read exactly once per direct VerifyTransfer call")
		assert.Equal(t, []time.Time{firstInstant, firstInstant}, observed)
	})
}
