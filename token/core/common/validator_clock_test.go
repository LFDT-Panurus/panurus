/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package common

import (
	"testing"
	"time"

	"github.com/LFDT-Panurus/panurus/token/driver"
	"github.com/LFDT-Panurus/panurus/token/services/interop/htlc"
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
