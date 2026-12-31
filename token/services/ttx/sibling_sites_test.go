/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package ttx_test

// Follow-up to GHSA-fp75-wf9h-gh57: defensive regression checks on the real message shapes of two
// sibling signing sites a review flagged as candidates for the same signing-oracle class --
// endorse.go's token-request signer (signer.Sign(tokenRequestToSign), DER ASN.1 bytes of a
// peer-controlled issue/transfer action and anchor) and interop/htlc's ClaimSigner.Sign
// (tokenRequestAndTxID || preimage). Neither message, as the real code actually shapes it, parses
// as an FSC protos.Command naming a creator. This checks the current real wire shapes; it is not a
// search over encodings for one that does parse, which is explicitly out of scope.
//
// The companion claims -- that by default the token identity provider cannot resolve the FSC
// node's default identity, and that an operator who deliberately reuses the node's cert+key as an
// x509 wallet does get a working signer for it -- are tested in
// token/services/identity/key_separation_test.go.

import (
	"testing"

	"github.com/LFDT-Panurus/panurus/token"
	"github.com/LFDT-Panurus/panurus/token/driver"
	"github.com/LFDT-Panurus/panurus/token/services/interop/htlc"
	"github.com/hyperledger-labs/fabric-smart-client/platform/view/services/viewservice/viewservicepb"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"
)

type captureSigner struct {
	signed []byte
}

func (s *captureSigner) Sign(msg []byte) ([]byte, error) {
	s.signed = append([]byte(nil), msg...)

	return []byte("sig"), nil
}

// TestEndorseSignedMessageIsRejectedAsACommand checks the real endorse.go message shape:
// both ProtocolV1 ASN.1 bytes and ProtocolV2 pre-hashed digest produced by TokenRequest.MarshalToSign
// for a peer-controlled issue action.
func TestEndorseSignedMessageIsRejectedAsACommand(t *testing.T) {
	for _, tc := range []struct {
		name    string
		version uint32
	}{
		{name: "ProtocolV1", version: driver.ProtocolV1},
		{name: "ProtocolV2", version: driver.ProtocolV2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := &token.Request{
				Anchor: "attacker-chosen-anchor",
				Actions: &driver.TokenRequest{
					Version: tc.version,
					Actions: []*driver.TypedAction{
						{Raw: []byte("attacker-controlled issue action bytes, as long as a real one")},
					},
				},
			}
			msg, err := r.MarshalToSign()
			require.NoError(t, err)

			cmd := &viewservicepb.Command{}
			if err := proto.Unmarshal(msg, cmd); err != nil {
				return // rejected outright: not a parseable command
			}
			require.Empty(t, cmd.GetHeader().GetCreator(), "the signed request must not parse with a creator")
		})
	}
}

// TestHTLCClaimSignedMessageIsRejectedAsACommand mirrors the previous test for htlc's
// ClaimSigner.Sign message shape: the real MarshalToSign() output concatenated with the preimage.
func TestHTLCClaimSignedMessageIsRejectedAsACommand(t *testing.T) {
	for _, tc := range []struct {
		name    string
		version uint32
	}{
		{name: "ProtocolV1", version: driver.ProtocolV1},
		{name: "ProtocolV2", version: driver.ProtocolV2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := &token.Request{
				Anchor: "attacker-chosen-anchor",
				Actions: &driver.TokenRequest{
					Version: tc.version,
					Actions: []*driver.TypedAction{
						{Raw: []byte("attacker-controlled claim transfer action bytes")},
					},
				},
			}
			tokenRequestAndTxID, err := r.MarshalToSign()
			require.NoError(t, err)

			capture := &captureSigner{}
			cs := &htlc.ClaimSigner{
				Recipient: capture,
				Preimage:  []byte("attacker-chosen preimage bytes"),
			}
			_, err = cs.Sign(tokenRequestAndTxID)
			require.NoError(t, err)
			require.NotEmpty(t, capture.signed)

			cmd := &viewservicepb.Command{}
			if err := proto.Unmarshal(capture.signed, cmd); err != nil {
				return
			}
			require.Empty(t, cmd.GetHeader().GetCreator(), "the claim message must not parse with a creator")
		})
	}
}
