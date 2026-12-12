/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package htlc

import (
	"context"
	"time"
)

type validationTimeKey struct{}

// WithValidationTime returns a copy of ctx that carries t as the instant every time-dependent
// condition of a token request is evaluated at.
//
// Validation reads the time in more than one place: the transfer validator checks the script and
// decides claim or reclaim, and the HTLC signature verifier decides which signature it wants. Two
// reads of the wall clock straddling a deadline give two different answers for one request, so
// the validator fixes the instant once, at the start of validation, and every check reads it from
// here.
func WithValidationTime(ctx context.Context, t time.Time) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}

	return context.WithValue(ctx, validationTimeKey{}, t)
}

// ValidationTimeFrom returns the instant set by WithValidationTime, and false if there is none.
func ValidationTimeFrom(ctx context.Context) (time.Time, bool) {
	if ctx == nil {
		return time.Time{}, false
	}
	t, ok := ctx.Value(validationTimeKey{}).(time.Time)

	return t, ok
}

// ValidationTime returns the instant set by WithValidationTime, or the local wall clock when ctx
// carries none.
func ValidationTime(ctx context.Context) time.Time {
	if t, ok := ValidationTimeFrom(ctx); ok {
		return t
	}

	return time.Now()
}
