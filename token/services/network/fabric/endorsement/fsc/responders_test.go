/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package fsc_test

import (
	"sync"
	"testing"

	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"
	"github.com/hyperledger-labs/fabric-smart-client/platform/fabric"
	fscview "github.com/hyperledger-labs/fabric-smart-client/platform/view/services/view"
	"github.com/hyperledger-labs/fabric-smart-client/platform/view/view"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/LFDT-Panurus/panurus/internal/mock/token/services/network/fabric/endorsement/fsc/mock"
	"github.com/LFDT-Panurus/panurus/token"
	"github.com/LFDT-Panurus/panurus/token/services/network/fabric/endorsement/fsc"
)

type stubView struct{ name string }

func (s *stubView) Call(view.Context) (any, error) { return s.name, nil }

// tagTranslator returns a translator provider whose calls are recorded in got.
func tagTranslator(tag string, got *[]string) fsc.TranslatorProviderFunc {
	return func(_ string, namespace string, _ *fabric.RWSet) (fsc.Translator, error) {
		*got = append(*got, tag+":"+namespace)

		return &mock.Translator{}, nil
	}
}

type captured struct {
	get     fsc.TMSTranslatorProviderFunc
	enabled func(token.TMSID) bool
	builds  int
}

func (c *captured) newView(get fsc.TMSTranslatorProviderFunc, enabled func(token.TMSID) bool) view.View {
	c.get, c.enabled = get, enabled
	c.builds++

	return &stubView{name: "responder"}
}

var (
	tmsA = token.TMSID{Network: "n", Channel: "c", Namespace: "A"}
	tmsB = token.TMSID{Network: "n", Channel: "c", Namespace: "B"}
	tmsC = token.TMSID{Network: "n", Channel: "c", Namespace: "C"}
)

// Premise of the bug: FSC keeps only the last responder registered for an initiator.
func TestFSCRegistryKeepsLastResponder(t *testing.T) {
	t.Parallel()
	reg := fscview.NewRegistry()
	require.NoError(t, reg.RegisterResponder(&stubView{"A"}, &fsc.RequestApprovalView{}))
	require.NoError(t, reg.RegisterResponder(&stubView{"B"}, &fsc.RequestApprovalView{}))

	got, err := reg.GetResponder(&fsc.RequestApprovalView{})
	require.NoError(t, err)
	assert.Equal(t, "B", got.(*stubView).name)
}

func TestResponderRegistrar_PerTMSDoNotCollide(t *testing.T) {
	t.Parallel()
	reg := fscview.NewRegistry()
	r := fsc.NewResponderRegistrar(reg)
	c := &captured{}
	var calls []string

	require.NoError(t, r.Register(tmsA, tagTranslator("A", &calls), c.newView))
	require.NoError(t, r.Register(tmsB, tagTranslator("B", &calls), c.newView))

	// the responder is built once and is the one both initiators resolve to
	assert.Equal(t, 1, c.builds)
	for _, initiator := range []any{&fsc.RequestApprovalView{}, &fsc.SetupPublicParamsView{}} {
		got, err := reg.GetResponder(initiator)
		require.NoError(t, err)
		assert.Equal(t, "responder", got.(*stubView).name)
	}

	// each TMS reaches its own translator provider, with its own namespace
	_, err := c.get(tmsA, "tx", nil)
	require.NoError(t, err)
	_, err = c.get(tmsB, "tx", nil)
	require.NoError(t, err)
	assert.Equal(t, []string{"A:A", "B:B"}, calls)

	assert.True(t, c.enabled(tmsA))
	assert.True(t, c.enabled(tmsB))
}

func TestResponderRegistrar_RejectsUnregisteredTMS(t *testing.T) {
	t.Parallel()
	r := fsc.NewResponderRegistrar(fscview.NewRegistry())
	c := &captured{}
	var calls []string
	require.NoError(t, r.Register(tmsA, tagTranslator("A", &calls), c.newView))

	assert.False(t, c.enabled(tmsC))
	_, err := c.get(tmsC, "tx", nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "not an endorser")
	assert.Empty(t, calls)
}

type failingRegistry struct {
	failures int
	calls    int
}

func (f *failingRegistry) RegisterResponder(view.View, any) error {
	f.calls++
	if f.failures > 0 {
		f.failures--

		return errors.New("boom")
	}

	return nil
}

func TestResponderRegistrar_RegistrationFailureIsRetried(t *testing.T) {
	t.Parallel()
	reg := &failingRegistry{failures: 1}
	r := fsc.NewResponderRegistrar(reg)
	c := &captured{}
	var calls []string

	err := r.Register(tmsA, tagTranslator("A", &calls), c.newView)
	require.Error(t, err)
	assert.False(t, c.enabled(tmsA), "a failed registration must not enable the TMS")

	// a later TMS retries the registration, as the first one did not complete
	require.NoError(t, r.Register(tmsB, tagTranslator("B", &calls), c.newView))
	assert.True(t, c.enabled(tmsB))
	assert.False(t, c.enabled(tmsA))
}

func TestResponderRegistrar_ConcurrentRegister(t *testing.T) {
	t.Parallel()
	reg := &failingRegistry{}
	r := fsc.NewResponderRegistrar(reg)
	c := &captured{}
	var calls []string

	var wg sync.WaitGroup
	for _, id := range []token.TMSID{tmsA, tmsB, tmsC} {
		wg.Go(func() {
			assert.NoError(t, r.Register(id, tagTranslator("x", &calls), c.newView))
		})
	}
	wg.Wait()

	assert.Equal(t, 1, c.builds)
	assert.Equal(t, 2, reg.calls, "one registration per initiator, regardless of the number of TMSs")
}
