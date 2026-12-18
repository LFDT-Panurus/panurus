/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package tms

import (
	"testing"

	"github.com/Chaguar/common/api/applicationpb"
	"github.com/Chaguar/common/api/msppb"
	"github.com/hyperledger-labs/fabric-smart-client/platform/fabric/driver"
	"github.com/hyperledger-labs/fabric-smart-client/platform/view"
	cb "github.com/hyperledger/fabric-protos-go-apiv2/common"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"
)

// fakeIdentityProvider returns a fixed signer and creator.
type fakeIdentityProvider struct {
	signer  Signer
	creator view.Identity
}

func (f *fakeIdentityProvider) DefaultSigningIdentity(string, string) (Signer, error) {
	return f.signer, nil
}

func (f *fakeIdentityProvider) DefaultIdentity(string, string) (view.Identity, error) {
	return f.creator, nil
}

// fakeSigner signs every message with a fixed signature.
type fakeSigner struct{}

func (fakeSigner) Sign([]byte) ([]byte, error) { return []byte("sig"), nil }
func (fakeSigner) Serialize() ([]byte, error)  { return []byte("signer"), nil }

// recordingBroadcaster counts the envelopes it is asked to broadcast.
type recordingBroadcaster struct{ calls int }

func (b *recordingBroadcaster) Broadcast(string, string, driver.TxID, *cb.Envelope) error {
	b.calls++

	return nil
}

// TestSubmitRejectsMissingIdentity checks that a node without a default signing identity, or
// without a default identity, gets an error instead of a panic or an envelope with no creator:
// FSC returns nil for both until an identity is loaded.
func TestSubmitRejectsMissingIdentity(t *testing.T) {
	creator, err := proto.Marshal(&msppb.Identity{MspId: "msp"})
	require.NoError(t, err)
	for name, tc := range map[string]struct {
		provider *fakeIdentityProvider
		want     string
	}{
		"no signing identity": {&fakeIdentityProvider{creator: creator}, "no default signing identity for [net:ch]"},
		"no identity":         {&fakeIdentityProvider{signer: fakeSigner{}}, "no default identity for [net:ch]"},
	} {
		t.Run(name, func(t *testing.T) {
			b := &recordingBroadcaster{}
			s := NewSubmitter(tc.provider, b)
			tx := &applicationpb.Tx{Namespaces: []*applicationpb.TxNamespace{{NsId: "ns"}}}

			require.ErrorContains(t, s.Submit("net", "ch", tx), tc.want)
			require.Zero(t, b.calls)
		})
	}
}
