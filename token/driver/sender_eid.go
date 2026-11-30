/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package driver

import (
	"context"

	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"
)

// ErrMultipleSenderEIDs marks an action that attempts to spend tokens belonging
// to more than one enrollment ID.
var ErrMultipleSenderEIDs = errors.New("an action can spend tokens of at most one enrollment ID")

// SingleEIDChecker verifies that all inputs of an action resolve to at most one
// distinct non-empty enrollment ID.
type SingleEIDChecker struct {
	firstEID string
}

// Observe records the resolved enrollment ID (or resolution error) for an input.
// A canceled context fails immediately. Empty enrollment IDs and
// ErrUnresolvableIdentity errors while ctx is live are skipped. On a conflict
// it returns the two distinct enrollment IDs and ErrMultipleSenderEIDs.
func (c *SingleEIDChecker) Observe(ctx context.Context, eID string, err error) (string, string, error) {
	if ctxErr := ctx.Err(); ctxErr != nil {
		if err != nil {
			return "", "", err
		}

		return "", "", ctxErr
	}
	if err != nil {
		if errors.Is(err, ErrUnresolvableIdentity) {
			return "", "", nil
		}

		return "", "", err
	}
	if eID == "" {
		return "", "", nil
	}
	if c.firstEID == "" {
		c.firstEID = eID

		return "", "", nil
	}
	if c.firstEID != eID {
		return c.firstEID, eID, ErrMultipleSenderEIDs
	}

	return "", "", nil
}
