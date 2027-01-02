/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package fsc_test

import (
	"context"
	"crypto/sha256"
	"testing"

	mock2 "github.com/LFDT-Panurus/panurus/internal/mock"
	"github.com/LFDT-Panurus/panurus/token"
	tokenmock "github.com/LFDT-Panurus/panurus/token/mock"
	"github.com/LFDT-Panurus/panurus/token/services/network/driver"
	"github.com/LFDT-Panurus/panurus/token/services/network/fabric/endorsement/fsc"
	"github.com/LFDT-Panurus/panurus/token/services/network/fabric/endorsement/fsc/mock"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/errors"
	"github.com/hyperledger-labs/fabric-smart-client/platform/fabric"
	fabricdriver "github.com/hyperledger-labs/fabric-smart-client/platform/fabric/driver"
	"github.com/hyperledger-labs/fabric-smart-client/platform/fabric/services/endorser"
	"github.com/hyperledger-labs/fabric-smart-client/platform/view"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestResponderView_CrossNetworkAndChannelRejected(t *testing.T) {
	t.Parallel()

	t.Run("cross-network same-channel with mismatched channel key rejected", func(t *testing.T) {
		t.Parallel()
		m := mockNewRequestApprovalResponderView(t, nil)
		m.fabricTx.NetworkReturns("other_network")
		m.channelProvider.GetChannelKeyCalls(func(_ context.Context, network, channel string) (*fabricdriver.ChannelKey, error) {
			switch network {
			case "other_network":
				return &fabricdriver.ChannelKey{Platform: fabric.DriverName, Channel: channel, GenesisHash: []byte("genesis-other")}, nil
			case "a_network":
				return &fabricdriver.ChannelKey{Platform: fabric.DriverName, Channel: channel, GenesisHash: []byte("genesis-tms")}, nil
			default:
				return nil, errors.Errorf("unexpected network [%s]", network)
			}
		})

		_, err := m.view.Call(m.ctx)
		require.Error(t, err)
		require.ErrorIs(t, err, fsc.ErrInvalidProposal)
		assert.Contains(t, err.Error(), "does not match tms id")
	})

	t.Run("cross-network same-channel when channel key cannot be resolved rejected", func(t *testing.T) {
		t.Parallel()
		m := mockNewRequestApprovalResponderView(t, nil)
		m.fabricTx.NetworkReturns("other_network")
		m.channelProvider.GetChannelKeyReturns(nil, errors.New("ledger unavailable"))

		_, err := m.view.Call(m.ctx)
		require.Error(t, err)
		require.ErrorIs(t, err, fsc.ErrInvalidProposal)
		assert.Contains(t, err.Error(), "failed to resolve channel key")
	})

	t.Run("channel mismatch rejected", func(t *testing.T) {
		t.Parallel()
		m := mockNewRequestApprovalResponderView(t, nil)
		m.fabricTx.ChannelReturns("other_channel")

		_, err := m.view.Call(m.ctx)
		require.Error(t, err)
		require.ErrorIs(t, err, fsc.ErrInvalidProposal)
		assert.Contains(t, err.Error(), "does not match tms id")
	})

	t.Run("nil signed proposal does not panic", func(t *testing.T) {
		t.Parallel()
		m := mockNewRequestApprovalResponderView(t, nil)
		m.fabricTx.SignedProposalReturns(nil)

		_, err := m.view.Call(m.ctx)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "proposal bytes are empty")
	})

	t.Run("nil proposal does not panic", func(t *testing.T) {
		t.Parallel()
		m := mockNewRequestApprovalResponderView(t, nil)
		m.fabricTx.ProposalReturns(nil)

		_, err := m.view.Call(m.ctx)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "proposal is nil")
	})
}

func TestResponderView_DualAliasNetworkAccepted(t *testing.T) {
	t.Parallel()

	sameChannelKey := func(_ context.Context, _, channel string) (*fabricdriver.ChannelKey, error) {
		return &fabricdriver.ChannelKey{
			Platform:    fabric.DriverName,
			Channel:     channel,
			GenesisHash: []byte("same-genesis-hash"),
		}, nil
	}

	t.Run("dual-alias local network accepted for invoke", func(t *testing.T) {
		t.Parallel()
		m := mockNewRequestApprovalResponderView(t, nil)
		// FSC resolves tx.Network() locally from the channel key and may return
		// a different alias (e.g. "default") when one Fabric network is configured
		// under two names and the TMS lives on the other alias ("a_network").
		m.fabricTx.NetworkReturns("default")
		m.channelProvider.GetChannelKeyCalls(sameChannelKey)

		_, err := m.view.Call(m.ctx)
		require.NoError(t, err)
	})

	t.Run("dual-alias local network accepted for setup", func(t *testing.T) {
		t.Parallel()
		m := mockNewSetupPublicParamsResponderView(t, nil)
		m.fabricTx.NetworkReturns("default")
		m.channelProvider.GetChannelKeyCalls(sameChannelKey)

		_, err := m.view.Call(m.ctx)
		require.NoError(t, err)
	})
}

func TestResponderView_SetupRejectsLedgerMismatchAndUnsignedOverwrite(t *testing.T) {
	t.Parallel()

	t.Run("unsigned first-time setup rejected when ledger already has setup params", func(t *testing.T) {
		t.Parallel()
		m := mockNewSetupPublicParamsResponderView(t, nil)
		m.tmsp.GetManagementServiceReturns(nil, token.ErrTMSNotFound)
		m.fabricTx.TransientReturns(map[string][]byte{
			fsc.TransientTMSIDKey:        m.tmsIDRaw,
			fsc.TransientPublicParamsKey: []byte("attacker-pp"),
		})
		m.rws.GetStateReturns([]byte("existing-ledger-pp"), nil)

		_, err := m.view.Call(m.ctx)
		require.Error(t, err)
		require.ErrorIs(t, err, fsc.ErrValidatePublicParams)
		assert.Contains(t, err.Error(), "already exist on ledger")
		assert.Equal(t, 1, m.rws.GetStateCallCount(), "must read setupKey via GetState to bind MVCC read-set")
		assert.Equal(t, 0, m.rws.GetDirectStateCallCount())
	})

	t.Run("re-setup rejected when local TMS current PP differs from ledger state", func(t *testing.T) {
		t.Parallel()
		m := mockNewSetupPublicParamsResponderView(t, nil)
		m.currentPP.SerializeReturns([]byte("stale-v1"), nil)
		m.rws.GetStateReturns([]byte("newer-v2"), nil)

		_, err := m.view.Call(m.ctx)
		require.Error(t, err)
		require.ErrorIs(t, err, fsc.ErrValidatePublicParams)
		assert.Contains(t, err.Error(), "do not match ledger state")
		assert.Equal(t, 1, m.rws.GetStateCallCount())
		assert.Equal(t, 0, m.rws.GetDirectStateCallCount())
	})

	t.Run("re-setup rejected when proposed PP is identical to current ledger state", func(t *testing.T) {
		t.Parallel()
		m := mockNewSetupPublicParamsResponderView(t, nil)
		identicalPP := []byte("a_public_params")
		m.currentPP.SerializeReturns(identicalPP, nil)
		m.rws.GetStateReturns(identicalPP, nil)

		_, err := m.view.Call(m.ctx)
		require.Error(t, err)
		require.ErrorIs(t, err, fsc.ErrValidatePublicParams)
		assert.Contains(t, err.Error(), "identical to current ledger state")
	})

	t.Run("re-setup uses PublicParamsHash rather than non-deterministic Serialize", func(t *testing.T) {
		t.Parallel()
		m := mockNewSetupPublicParamsResponderView(t, nil)
		ledgerRaw := []byte("canonical-ledger-pp-with-extradata-map")
		ledgerHash := sha256.Sum256(ledgerRaw)

		// Build a TMS whose PublicParamsManager returns the exact ledger hash while
		// currentPP.Serialize() returns completely different (non-deterministic) bytes.
		tmsMock := &mock2.TokenManagerService{}
		ppMock := &mock2.PublicParameters{}
		ppMock.IssuersReturns([]token.Identity{currentIssuer})
		ppMock.SerializeReturns([]byte("non-deterministic-re-marshaled-bytes"), nil)
		ppmMock := &mock2.PublicParamsManager{}
		ppmMock.PublicParametersReturns(ppMock)
		ppmMock.PublicParamsHashReturns(ledgerHash[:])
		tmsMock.PublicParamsManagerReturns(ppmMock)
		tmsMock.DeserializerReturns(m.deserializer)
		vp := &tokenmock.VaultProvider{}
		vault := &mock2.Vault{}
		vault.QueryEngineReturns(&mock2.QueryEngine{})
		vp.VaultReturns(vault, nil)
		tms, err := token.NewManagementService(token.TMSID{Network: "a_network", Channel: "a_channel", Namespace: "a_namespace"}, tmsMock, nil, vp, nil, nil)
		require.NoError(t, err)

		m.tmsp.GetManagementServiceReturns(tms, nil)
		m.rws.GetStateReturns(ledgerRaw, nil)

		_, err = m.view.Call(m.ctx)
		require.NoError(t, err)
		assert.Equal(t, 0, ppMock.SerializeCallCount(), "must not re-serialize when PublicParamsHash is available")
	})

	t.Run("setup fails closed when keyTranslator is nil", func(t *testing.T) {
		t.Parallel()
		m := mockNewSetupPublicParamsResponderView(t, nil)
		viewWithoutKT := fsc.NewResponderView(
			nil,
			func(_ token.TMSID, _ string, _ *fabric.RWSet) (fsc.Translator, error) {
				return m.translator, nil
			},
			m.es,
			m.tmsp,
			nil,
			m.channelProvider,
			m.ppValidator,
			nil,
		)

		_, err := viewWithoutKT.Call(m.ctx)
		require.Error(t, err)
		require.ErrorIs(t, err, fsc.ErrValidatePublicParams)
		assert.Contains(t, err.Error(), "key translator is not configured")
	})
}

func TestResponderView_SetupReSetupPayloadBinding(t *testing.T) {
	t.Parallel()

	var capturedA, capturedB, capturedUpgraded []byte
	captureVerifier := func(dst *[]byte) *capturingVerifier {
		return &capturingVerifier{captured: dst}
	}

	// Capture digest for TMS A with prevPP = "v1"
	mA := mockNewSetupPublicParamsResponderView(t, &token.TMSID{Network: "netA", Channel: "ch1", Namespace: "ns1"})
	mA.fabricTx.ChaincodeReturns("ns1")
	mA.currentPP.SerializeReturns([]byte("v1"), nil)
	mA.rws.GetStateReturns([]byte("v1"), nil)
	mA.deserializer.GetIssuerVerifierReturns(captureVerifier(&capturedA), nil)
	_, err := mA.view.Call(mA.ctx)
	require.NoError(t, err)

	// Capture digest for TMS B with same prevPP = "v1" and same newPP
	mB := mockNewSetupPublicParamsResponderView(t, &token.TMSID{Network: "netB", Channel: "ch1", Namespace: "ns1"})
	mB.fabricTx.ChaincodeReturns("ns1")
	mB.currentPP.SerializeReturns([]byte("v1"), nil)
	mB.rws.GetStateReturns([]byte("v1"), nil)
	mB.deserializer.GetIssuerVerifierReturns(captureVerifier(&capturedB), nil)
	_, err = mB.view.Call(mB.ctx)
	require.NoError(t, err)

	// Capture digest for TMS A after upgrade to prevPP = "v2"
	mUp := mockNewSetupPublicParamsResponderView(t, &token.TMSID{Network: "netA", Channel: "ch1", Namespace: "ns1"})
	mUp.fabricTx.ChaincodeReturns("ns1")
	mUp.currentPP.SerializeReturns([]byte("v2"), nil)
	mUp.rws.GetStateReturns([]byte("v2"), nil)
	mUp.deserializer.GetIssuerVerifierReturns(captureVerifier(&capturedUpgraded), nil)
	_, err = mUp.view.Call(mUp.ctx)
	require.NoError(t, err)

	// Cross-TMS and downgrade replay must produce distinct signing payloads
	assert.NotEqual(t, capturedA, capturedB)
	assert.NotEqual(t, capturedA, capturedUpgraded)
}

type capturingVerifier struct {
	captured *[]byte
}

func (c *capturingVerifier) Verify(message, _ []byte) error {
	*c.captured = append([]byte(nil), message...)

	return nil
}

type networkAwareEndorserService struct {
	*mock.EndorserService
	capturedNetwork string
}

func (n *networkAwareEndorserService) NewTransactionForNetwork(ctx view.Context, network string, opts ...fabric.TransactionOption) (*endorser.Transaction, error) {
	n.capturedNetwork = network

	return nil, errors.New("stop after capturing network")
}

func TestInitiators_PassTMSNetworkToNetworkAwareEndorserService(t *testing.T) {
	t.Parallel()

	ctx := &mock.Context{}
	ctx.ContextReturns(context.Background())
	tmsID := token.TMSID{Network: "non-default-net", Channel: "ch1", Namespace: "ns1"}

	t.Run("RequestApprovalView passes TMSID.Network", func(t *testing.T) {
		t.Parallel()
		es := &networkAwareEndorserService{EndorserService: &mock.EndorserService{}}
		v := fsc.NewRequestApprovalView(tmsID, driver.TxID{Creator: []byte("a_creator"), Nonce: []byte("a_nonce")}, []byte("req"), nil, nil, es, nil)
		_, err := v.Call(ctx)
		require.Error(t, err)
		assert.Equal(t, "non-default-net", es.capturedNetwork)
		assert.Equal(t, 0, es.NewTransactionCallCount())
	})

	t.Run("SetupPublicParamsView passes TMSID.Network", func(t *testing.T) {
		t.Parallel()
		es := &networkAwareEndorserService{EndorserService: &mock.EndorserService{}}
		v := fsc.NewSetupPublicParamsView(tmsID, driver.TxID{Creator: []byte("a_creator"), Nonce: []byte("a_nonce")}, []byte("pp"), nil, nil, es)
		_, err := v.Call(ctx)
		require.Error(t, err)
		assert.Equal(t, "non-default-net", es.capturedNetwork)
		assert.Equal(t, 0, es.NewTransactionCallCount())
	})
}

func TestEndorsementService_EmptyEndorsersRejected(t *testing.T) {
	t.Parallel()
	for _, policy := range []string{fsc.OneOutNPolicy, fsc.AllPolicy} {
		t.Run(policy, func(t *testing.T) {
			t.Parallel()
			ctx := &mock.Context{}
			ctx.ContextReturns(context.Background())

			svc := &fsc.EndorsementService{
				TmsID:      token.TMSID{Network: "net", Channel: "ch", Namespace: "ns"},
				PolicyType: policy,
				Endorsers:  nil,
			}

			_, err := svc.Endorse(ctx, []byte("req"), []byte("signer"), driver.TxID{}, nil)
			require.Error(t, err)
			assert.Contains(t, err.Error(), "no endorsers configured")
		})
	}
}

func TestResponderView_SetupRejectsUnexpectedTransientField(t *testing.T) {
	t.Parallel()
	m := mockNewSetupPublicParamsResponderView(t, nil)
	m.tmsp.GetManagementServiceReturns(nil, token.ErrTMSNotFound)
	m.fabricTx.TransientReturns(map[string][]byte{
		fsc.TransientTMSIDKey:        m.tmsIDRaw,
		fsc.TransientPublicParamsKey: []byte("a_public_params"),
		"unexpected_key":             []byte("smuggled"),
	})

	_, err := m.view.Call(m.ctx)
	require.Error(t, err)
	require.ErrorIs(t, err, fsc.ErrInvalidTransient)
	assert.Contains(t, err.Error(), "unexpected transient field")
}
