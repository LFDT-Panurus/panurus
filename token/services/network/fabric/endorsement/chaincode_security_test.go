/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package endorsement_test

import (
	"testing"

	"github.com/LFDT-Panurus/panurus/token"
	"github.com/LFDT-Panurus/panurus/token/services/network/driver"
	"github.com/LFDT-Panurus/panurus/token/services/network/fabric/config"
	"github.com/LFDT-Panurus/panurus/token/services/network/fabric/endorsement"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestChaincodeEndorsementService_RejectsReservedTokenRequestMetadata(t *testing.T) {
	t.Parallel()
	svc := endorsement.NewChaincodeEndorsementService(
		token.TMSID{Network: "net", Channel: "ch", Namespace: "ns"},
		config.EndorserSelection{},
	)

	_, err := svc.Endorse(
		nil,
		[]byte("real-request"),
		[]byte("signer"),
		driver.TxID{},
		driver.TransientMap{"token_request": []byte("attacker-request")},
	)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "reserved transient key")
}

func TestEndorserService_NewTransactionForNetworkRejectsNilProvider(t *testing.T) {
	t.Parallel()
	es := endorsement.NewEndorserService(nil, nil)

	_, err := es.NewTransactionForNetwork(nil, "custom-net")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "fabric network provider is not configured")
}
