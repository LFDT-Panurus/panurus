/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package evm

import (
	"context"
	"testing"

	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"
	"github.com/hyperledger-labs/fabric-smart-client/platform/view/view"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	token2 "github.com/LFDT-Panurus/panurus/token"
	"github.com/LFDT-Panurus/panurus/x/token/services/network/evm/abi"
	"github.com/LFDT-Panurus/panurus/x/token/services/network/evm/client"
	"github.com/LFDT-Panurus/panurus/x/token/services/network/evm/crypto"
	"github.com/LFDT-Panurus/panurus/x/token/services/network/evm/eip712"
	"github.com/LFDT-Panurus/panurus/x/token/services/network/evm/endorsement"
	mock "github.com/LFDT-Panurus/panurus/x/token/services/network/evm/internal/mock/client"
)

// testViewContext is a view.Context that only carries a context.Context; any other use panics.
type fullViewContext = view.Context

type testViewContext struct {
	fullViewContext
	c context.Context //nolint:containedctx
}

func (c testViewContext) Context() context.Context { return c.c }

func viewCtx(t *testing.T) testViewContext {
	t.Helper()

	return testViewContext{c: t.Context()}
}

// setupHarness is a Network whose chain holds currentPP, with an endorser stub and a recording
// authorizer.
type setupHarness struct {
	n          *Network
	endorser   *stubEndorser
	evm        *mock.EVMClient
	authorizer *recordingAuthorizer
	tmsID      token2.TMSID
}

type recordingAuthorizer struct {
	calls int
	msg   []byte
	tmsID token2.TMSID
	auth  *endorsement.SetupAuthorization
	err   error
}

func (r *recordingAuthorizer) authorize(_ view.Context, tmsID token2.TMSID, msg []byte) (*endorsement.SetupAuthorization, error) {
	r.calls++
	r.msg = msg
	r.tmsID = tmsID

	return r.auth, r.err
}

const harnessVersion = uint64(4)

func newSetupHarness(t *testing.T, currentPP []byte) *setupHarness {
	t.Helper()
	evm := &mock.EVMClient{}
	evm.CallStub = chainHolding(currentPP, harnessVersion)
	n := testNetwork(t, evm, nil)
	h := &setupHarness{
		n:        n,
		evm:      evm,
		endorser: &stubEndorser{result: &endorsement.Result{Anchor: "anchor", Endorsements: [][]byte{{0x01}}}},
		authorizer: &recordingAuthorizer{
			auth: &endorsement.SetupAuthorization{Signer: []byte("issuer"), Signature: []byte("sig")},
		},
		tmsID: token2.TMSID{Network: "evm", Namespace: testNamespace},
	}
	n.SetEndorsementFactoryByID(func(token2.TMSID) (EndorsementService, error) { return h.endorser, nil })

	return h
}

// TestSetupPublicParamsFirstTimeSendsNoAuthorization: a chain with no parameters has no issuer to ask.
func TestSetupPublicParamsFirstTimeSendsNoAuthorization(t *testing.T) {
	h := newSetupHarness(t, nil)
	h.n.SetSetupAuthorizer(h.authorizer.authorize)

	_, err := h.n.SetupPublicParams(viewCtx(t), h.tmsID, []byte("new-pp"), nil, driverTxID())
	require.NoError(t, err)
	assert.Zero(t, h.authorizer.calls)
	require.NotNil(t, h.endorser.seen)
	assert.Nil(t, h.endorser.seen.SetupAuthorization)
}

// TestSetupPublicParamsAuthorizesAReplacement: the endorsers receive an authorization over the exact
// message they will check: this TokenState's domain, the chain's current parameters and the new ones.
func TestSetupPublicParamsAuthorizesAReplacement(t *testing.T) {
	h := newSetupHarness(t, []byte("current-pp"))
	h.n.SetSetupAuthorizer(h.authorizer.authorize)

	_, err := h.n.SetupPublicParams(viewCtx(t), h.tmsID, []byte("new-pp"), nil, driverTxID())
	require.NoError(t, err)

	binding, err := h.n.binding(testNamespace)
	require.NoError(t, err)
	domain := eip712.Domain{ChainID: bigInt(testChainID), VerifyingContract: binding.tokenState}
	assert.Equal(t, 1, h.authorizer.calls)
	assert.Equal(t, h.tmsID, h.authorizer.tmsID)
	assert.Equal(t, endorsement.SetupAuthorizationMessage(domain, harnessVersion, []byte("current-pp"), []byte("new-pp")), h.authorizer.msg)

	require.NotNil(t, h.endorser.seen)
	assert.Equal(t, h.authorizer.auth, h.endorser.seen.SetupAuthorization)
	assert.Equal(t, []byte("new-pp"), h.endorser.seen.PublicParamsRaw)
	assert.NotEmpty(t, h.endorser.seen.Anchor)
	require.NoError(t, h.endorser.seen.Validate())
}

// TestSetupPublicParamsRefusesWhatItCannotAuthorize: if this node cannot produce the authorization,
// it asks no endorser, since the endorsers would only refuse.
func TestSetupPublicParamsRefusesWhatItCannotAuthorize(t *testing.T) {
	t.Run("no authorizer installed", func(t *testing.T) {
		h := newSetupHarness(t, []byte("current-pp"))
		_, err := h.n.SetupPublicParams(viewCtx(t), h.tmsID, []byte("new-pp"), nil, driverTxID())
		require.Error(t, err)
		assert.Nil(t, h.endorser.seen)
	})

	t.Run("authorizer fails", func(t *testing.T) {
		h := newSetupHarness(t, []byte("current-pp"))
		h.authorizer.err = errors.New("this node holds no issuer key")
		h.n.SetSetupAuthorizer(h.authorizer.authorize)

		_, err := h.n.SetupPublicParams(viewCtx(t), h.tmsID, []byte("new-pp"), nil, driverTxID())
		require.Error(t, err)
		assert.Contains(t, err.Error(), "holds no issuer key")
		assert.Nil(t, h.endorser.seen)
	})

	t.Run("authorizer returns nil authorization", func(t *testing.T) {
		h := newSetupHarness(t, []byte("current-pp"))
		h.authorizer.auth = nil
		h.n.SetSetupAuthorizer(h.authorizer.authorize)

		_, err := h.n.SetupPublicParams(viewCtx(t), h.tmsID, []byte("new-pp"), nil, driverTxID())
		require.Error(t, err)
		assert.Contains(t, err.Error(), "returned no authorization")
		assert.Nil(t, h.endorser.seen)
	})

	t.Run("chain read fails", func(t *testing.T) {
		h := newSetupHarness(t, []byte("current-pp"))
		h.evm.CallStub = nil
		h.evm.CallReturns(nil, errors.New("rpc down"))
		h.n.SetSetupAuthorizer(h.authorizer.authorize)

		_, err := h.n.SetupPublicParams(viewCtx(t), h.tmsID, []byte("new-pp"), nil, driverTxID())
		require.Error(t, err, "an unreadable chain must not be taken for an empty one")
		assert.Zero(t, h.authorizer.calls)
		assert.Nil(t, h.endorser.seen)
	})

	t.Run("unconfigured namespace", func(t *testing.T) {
		h := newSetupHarness(t, []byte("current-pp"))
		h.n.SetSetupAuthorizer(h.authorizer.authorize)

		_, err := h.n.SetupPublicParams(viewCtx(t), token2.TMSID{Network: "evm", Namespace: "other"}, []byte("new-pp"), nil, driverTxID())
		require.Error(t, err)
		assert.Nil(t, h.endorser.seen)
	})
}

// --- signSetupAuthorization -------------------------------------------------------------------------

type fakeSigner struct {
	sig []byte
	err error
}

func (s fakeSigner) Sign([]byte) ([]byte, error) { return s.sig, s.err }

func TestSignSetupAuthorization(t *testing.T) {
	issuers := []token2.Identity{[]byte("a"), []byte("b"), []byte("c")}
	msg := []byte("msg")

	t.Run("signs with the first issuer it holds a key for", func(t *testing.T) {
		var asked []string
		auth, err := signSetupAuthorization(t.Context(), issuers, func(_ context.Context, id token2.Identity) (token2.Signer, error) {
			asked = append(asked, string(id))
			if string(id) == "a" {
				return nil, errors.New("no key")
			}

			return fakeSigner{sig: []byte("sig-" + string(id))}, nil
		}, msg)
		require.NoError(t, err)
		assert.Equal(t, &endorsement.SetupAuthorization{Signer: []byte("b"), Signature: []byte("sig-b")}, auth)
		assert.Equal(t, []string{"a", "b"}, asked, "stops at the first key it holds")
	})

	t.Run("signs the message it is given", func(t *testing.T) {
		var got []byte
		_, err := signSetupAuthorization(t.Context(), issuers[:1], func(context.Context, token2.Identity) (token2.Signer, error) {
			return signerFunc(func(m []byte) ([]byte, error) {
				got = m

				return []byte("s"), nil
			}), nil
		}, msg)
		require.NoError(t, err)
		assert.Equal(t, msg, got)
	})

	t.Run("a signing failure is not skipped", func(t *testing.T) {
		_, err := signSetupAuthorization(t.Context(), issuers, func(context.Context, token2.Identity) (token2.Signer, error) {
			return fakeSigner{err: errors.New("hsm down")}, nil
		}, msg)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "hsm down")
	})

	t.Run("no key of any issuer", func(t *testing.T) {
		_, err := signSetupAuthorization(t.Context(), issuers, func(context.Context, token2.Identity) (token2.Signer, error) {
			return nil, errors.New("no key")
		}, msg)
		require.Error(t, err)
	})

	t.Run("no issuers", func(t *testing.T) {
		_, err := signSetupAuthorization(t.Context(), nil, func(context.Context, token2.Identity) (token2.Signer, error) {
			t.Fatal("must not look for a key")

			return nil, nil
		}, msg)
		require.Error(t, err)
	})
}

type signerFunc func([]byte) ([]byte, error)

func (f signerFunc) Sign(m []byte) ([]byte, error) { return f(m) }

// chainHolding answers the three reads a public-parameters fetch makes.
func chainHolding(raw []byte, version uint64) func(context.Context, client.Address, []byte, string) ([]byte, error) {
	return func(_ context.Context, _ client.Address, data []byte, _ string) ([]byte, error) {
		switch string(data) {
		case string(abi.MethodID("getPublicParamsVersion()")):
			return abiUint(version), nil
		case string(abi.MethodID("getPublicParamsHash()")):
			return crypto.SHA256(raw), nil
		default:
			return abiBytes(raw), nil
		}
	}
}
