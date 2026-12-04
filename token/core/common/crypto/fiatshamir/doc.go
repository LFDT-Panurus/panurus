/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

// Package fiatshamir provides a driver-neutral Fiat–Shamir transcript: a
// running hash state (see package hashsuite) into which protocol messages are absorbed and
// from which challenges are squeezed as scalars of a mathlib curve.
package fiatshamir
