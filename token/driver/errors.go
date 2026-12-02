/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package driver

import "errors"

var (
	// ErrTMSNotFound signals that no TMS exists yet for the requested identifier
	// (e.g. no public parameters have been set up), as opposed to some other
	// failure while trying to retrieve/build it. It lives here, rather than in
	// token or token/core, so that both can expose the same sentinel without the
	// public API facade importing a driver implementation package.
	ErrTMSNotFound = errors.New("tms not found")
)

// ErrEmptyIdentity signals that an empty identity was supplied where a non-empty one is required.
// It is declared here so the token API can report it without depending on a storage package.
var ErrEmptyIdentity = errors.New("empty identity")
