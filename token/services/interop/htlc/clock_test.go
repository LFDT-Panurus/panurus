/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package htlc_test

import (
	"context"
	"testing"
	"time"

	"github.com/LFDT-Panurus/panurus/token/services/interop/htlc"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestValidationTime(t *testing.T) {
	t.Parallel()

	pinned := time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC)

	got, ok := htlc.ValidationTimeFrom(htlc.WithValidationTime(t.Context(), pinned))
	require.True(t, ok)
	assert.Equal(t, pinned, got)
	assert.Equal(t, pinned, htlc.ValidationTime(htlc.WithValidationTime(t.Context(), pinned)))

	_, ok = htlc.ValidationTimeFrom(t.Context())
	assert.False(t, ok, "a context nobody pinned carries no validation time")
	//nolint:staticcheck // a nil context must not panic
	_, ok = htlc.ValidationTimeFrom(nil)
	assert.False(t, ok)

	//nolint:staticcheck // a nil parent context must not panic
	got, ok = htlc.ValidationTimeFrom(htlc.WithValidationTime(nil, pinned))
	require.True(t, ok)
	assert.Equal(t, pinned, got)

	before := time.Now()
	now := htlc.ValidationTime(context.Background())
	assert.False(t, now.Before(before), "without a pinned time the wall clock is used")
}
