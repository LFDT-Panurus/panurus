/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package common

import (
	"testing"

	dmock "github.com/LFDT-Panurus/panurus/internal/mock"
	"github.com/LFDT-Panurus/panurus/token/driver"
	"github.com/LFDT-Panurus/panurus/token/driver/protos-go/v1/request"
	"github.com/LFDT-Panurus/panurus/token/services/logging"
	"github.com/LFDT-Panurus/panurus/token/services/utils"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"
)

// TestVerifyTokenRequestFromRaw_ProtocolVersions verifies that VerifyTokenRequestFromRaw
// accepts ProtocolV1 and ProtocolV2, enforces SetMinProtocolVersion, and rejects unsupported versions.
func TestVerifyTokenRequestFromRaw_ProtocolVersions(t *testing.T) {
	t.Parallel()

	marshalProtoVersion := func(t *testing.T, version uint32) []byte {
		t.Helper()
		raw, err := proto.Marshal(&request.TokenRequest{
			Version: version,
			Actions: []*request.Action{{
				Action: &request.Action_TypedAction{
					TypedAction: &request.TypedAction{
						Type: request.ActionType_ACTION_TYPE_TRANSFER,
						Raw:  []byte("transfer-action"),
					},
				},
			}},
		})
		require.NoError(t, err)

		return raw
	}

	tests := []struct {
		name               string
		minProtocolVersion uint32
		requestVersion     uint32
		expectedErr        error
	}{
		{
			name:               "Version 0 rejected as unsupported",
			minProtocolVersion: 0,
			requestVersion:     0,
			expectedErr:        driver.ErrUnsupportedVersion,
		},
		{
			name:               "No minimum accepts V1",
			minProtocolVersion: 0,
			requestVersion:     driver.ProtocolV1,
		},
		{
			name:               "No minimum accepts V2",
			minProtocolVersion: 0,
			requestVersion:     driver.ProtocolV2,
		},
		{
			name:               "Minimum V1 accepts V1",
			minProtocolVersion: driver.ProtocolV1,
			requestVersion:     driver.ProtocolV1,
		},
		{
			name:               "Minimum V1 accepts V2",
			minProtocolVersion: driver.ProtocolV1,
			requestVersion:     driver.ProtocolV2,
		},
		{
			name:               "Minimum V2 rejects V1",
			minProtocolVersion: driver.ProtocolV2,
			requestVersion:     driver.ProtocolV1,
			expectedErr:        driver.ErrVersionBelowMinimum,
		},
		{
			name:               "Minimum V2 accepts V2",
			minProtocolVersion: driver.ProtocolV2,
			requestVersion:     driver.ProtocolV2,
		},
		{
			name:               "Unknown version 3 rejected",
			minProtocolVersion: 0,
			requestVersion:     driver.ProtocolV2 + 1,
			expectedErr:        driver.ErrUnsupportedVersion,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			actionDeserializer := &dmock.ActionDeserializer[driver.TransferAction, driver.IssueAction]{}
			actionDeserializer.DeserializeActionsReturns(nil, []driver.TransferAction{&dmock.TransferAction{}}, nil)
			validator := NewValidator[driver.PublicParameters, driver.Input, driver.TransferAction, driver.IssueAction, driver.Deserializer](
				logging.MustGetLogger(), nil, nil, utils.DefaultResourceLimits(), actionDeserializer, nil, nil, nil,
			)
			validator.SetMinProtocolVersion(tt.minProtocolVersion)

			raw := marshalProtoVersion(t, tt.requestVersion)
			actions, attrs, err := validator.VerifyTokenRequestFromRaw(t.Context(), nil, "anchor-1", raw)
			if tt.expectedErr != nil {
				require.Error(t, err)
				assert.ErrorIs(t, err, tt.expectedErr)

				return
			}
			require.NoError(t, err)
			require.Len(t, actions, 1)
			require.NotEmpty(t, attrs[TokenRequestToSign])

			tr := &driver.TokenRequest{}
			require.NoError(t, tr.FromBytes(raw))
			expectedMsg, err := tr.MarshalToMessageToSign([]byte("anchor-1"))
			require.NoError(t, err)
			assert.Equal(t, expectedMsg, attrs[TokenRequestToSign])
		})
	}
}
