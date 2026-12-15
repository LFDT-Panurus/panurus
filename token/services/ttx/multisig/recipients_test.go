/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package multisig_test

import (
	"testing"

	"github.com/LFDT-Panurus/panurus/token"
	"github.com/LFDT-Panurus/panurus/token/services/ttx/multisig"
	"github.com/stretchr/testify/require"
)

func TestRequestRecipientIdentity_RejectsFewerThanTwoParties(t *testing.T) {
	_, err := multisig.RequestRecipientIdentity(nil, nil)
	require.ErrorContains(t, err, "at least 2 parties")

	_, err = multisig.RequestRecipientIdentity(nil, []token.Identity{[]byte("alice")})
	require.ErrorContains(t, err, "at least 2 parties")
}
