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

// CheckSingleSenderEID resolves the enrollment ID of each of n inputs with resolve.
// It fails with ErrMultipleSenderEIDs when two inputs resolve to different
// enrollment IDs. Inputs that resolve to an empty enrollment ID, or to an error
// carrying ErrUnresolvableIdentity, are skipped. Any other error, or a canceled
// ctx, fails the check. Errors do not carry the enrollment IDs.
func CheckSingleSenderEID(ctx context.Context, n int, resolve func(i int) (string, error)) error {
	first := ""
	for i := range n {
		eID, err := resolve(i)
		if ctxErr := ctx.Err(); ctxErr != nil {
			return errors.Join(ctxErr, err)
		}
		if errors.Is(err, ErrUnresolvableIdentity) {
			continue
		}
		if err != nil {
			return errors.WithMessagef(err, "failed resolving enrollment ID of input [%d]", i)
		}
		if eID == "" {
			continue
		}
		if first == "" {
			first = eID

			continue
		}
		if first != eID {
			return errors.Wrapf(ErrMultipleSenderEIDs, "input [%d] belongs to another enrollment ID", i)
		}
	}

	return nil
}
