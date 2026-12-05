/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package sdk

import (
	"sync"
	"testing"
	"time"

	"github.com/LFDT-Panurus/panurus/token"
	ftscore "github.com/LFDT-Panurus/panurus/token/core"
	"github.com/LFDT-Panurus/panurus/token/services/network"
	"github.com/LFDT-Panurus/panurus/token/services/network/mocks"
	"github.com/LFDT-Panurus/panurus/token/services/storage/auditdb"
	"github.com/LFDT-Panurus/panurus/token/services/storage/identitydb"
	"github.com/LFDT-Panurus/panurus/token/services/storage/tokendb"
	"github.com/LFDT-Panurus/panurus/token/services/storage/ttxdb"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"
	"github.com/hyperledger-labs/fabric-smart-client/platform/common/driver"
	dig2 "github.com/hyperledger-labs/fabric-smart-client/platform/common/sdk/dig"
	"github.com/stretchr/testify/require"
	"go.uber.org/dig"
)

// stopRecorder records, in order, what was stopped.
type stopRecorder struct {
	mu     sync.Mutex
	events []string
}

func (r *stopRecorder) add(e string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.events = append(r.events, e)
}

func (r *stopRecorder) list() []string {
	r.mu.Lock()
	defer r.mu.Unlock()

	return append([]string(nil), r.events...)
}

type fakeConfig struct {
	driver.ConfigService
}

func (fakeConfig) GetBool(string) bool { return true }

// fakeBaseSDK is the SDK the token SDK wraps. Only Container, ConfigService and Stop are used.
type fakeBaseSDK struct {
	dig2.SDK
	c   *dig.Container
	rec *stopRecorder
}

func (f *fakeBaseSDK) Container() *dig.Container { return f.c }

func (f *fakeBaseSDK) ConfigService() driver.ConfigService { return fakeConfig{} }

func (f *fakeBaseSDK) Stop() error {
	f.rec.add("base")

	return nil
}

type stoppableNetwork struct {
	*mocks.Network
	rec *stopRecorder
	err error
}

func (n *stoppableNetwork) Stop() error {
	n.rec.add("network")

	return n.err
}

type stoppableDriver struct {
	*mocks.Driver
	rec *stopRecorder
}

func (d *stoppableDriver) Stop() error {
	d.rec.add("driver")

	return nil
}

// stoppableSelectors is a selector manager provider that runs background work.
type stoppableSelectors struct {
	token.SelectorManagerProvider
	rec *stopRecorder
}

func (s *stoppableSelectors) Stop() error {
	s.rec.add("selectors")

	return nil
}

// stoppableCertifier is a certification client provider that runs background work.
type stoppableCertifier struct {
	token.CertificationClientProvider
	rec *stopRecorder
}

func (s *stoppableCertifier) Stop() error {
	s.rec.add("certifier")

	return nil
}

// stoppableStores are store service managers that run background work.
type (
	ttxStores struct {
		ttxdb.StoreServiceManager
		rec *stopRecorder
	}
	tokenStores struct {
		tokendb.StoreServiceManager
		rec *stopRecorder
	}
	auditStores struct {
		auditdb.StoreServiceManager
		rec *stopRecorder
	}
	identityStores struct {
		identitydb.StoreServiceManager
		rec *stopRecorder
	}
)

func (s *ttxStores) Stop() error {
	s.rec.add("ttxdb")

	return nil
}

func (s *tokenStores) Stop() error {
	s.rec.add("tokendb")

	return nil
}

func (s *auditStores) Stop() error {
	s.rec.add("auditdb")

	return errors.New("audit_err")
}

func (s *identityStores) Stop() error {
	s.rec.add("identitydb")

	return nil
}

func newTestSDK(t *testing.T, rec *stopRecorder, networkErr error) *SDK {
	t.Helper()

	n := &stoppableNetwork{Network: &mocks.Network{}, rec: rec, err: networkErr}
	n.LocalMembershipReturns(&mocks.LocalMembership{})
	d := &stoppableDriver{Driver: &mocks.Driver{}, rec: rec}
	d.NewReturns(n, nil)
	np := network.NewProvider(nil)
	np.RegisterDriver(d)
	_, err := np.GetNetwork("net", "chan")
	require.NoError(t, err)

	c := dig.New()
	require.NoError(t, c.Provide(func() *network.Provider { return np }))
	require.NoError(t, c.Provide(func() *ftscore.TMSProvider { return ftscore.NewTMSProvider(nil, nil, nil) }))
	require.NoError(t, c.Provide(func() ttxdb.StoreServiceManager { return &ttxStores{rec: rec} }))
	require.NoError(t, c.Provide(func() tokendb.StoreServiceManager { return &tokenStores{rec: rec} }))
	require.NoError(t, c.Provide(func() auditdb.StoreServiceManager { return &auditStores{rec: rec} }))
	require.NoError(t, c.Provide(func() identitydb.StoreServiceManager { return &identityStores{rec: rec} }))
	require.NoError(t, c.Provide(func() token.CertificationClientProvider { return &stoppableCertifier{rec: rec} }))
	require.NoError(t, c.Provide(func() token.SelectorManagerProvider { return &stoppableSelectors{rec: rec} }))

	return NewFrom(&fakeBaseSDK{c: c, rec: rec})
}

func TestStopStopsNetworksBeforeTheUnderlyingSDK(t *testing.T) {
	rec := &stopRecorder{}
	p := newTestSDK(t, rec, errors.New("network_err"))

	err := p.Stop()

	require.ErrorContains(t, err, "network_err")
	require.ErrorContains(t, err, "audit_err", "a failing step must not hide the others")
	require.NotContains(t, err.Error(), "token management services")
	require.Equal(t, []string{"network", "driver", "selectors", "certifier", "ttxdb", "tokendb", "auditdb", "identitydb", "base"}, rec.list())
}

func TestStopIsIdempotent(t *testing.T) {
	rec := &stopRecorder{}
	p := newTestSDK(t, rec, nil)

	_ = p.Stop()
	_ = p.Stop()

	require.Equal(t, []string{"network", "driver", "selectors", "certifier", "ttxdb", "tokendb", "auditdb", "identitydb", "base", "selectors", "certifier", "ttxdb", "tokendb", "auditdb", "identitydb", "base"}, rec.list())
}

func TestStopBoundsAStepThatHangs(t *testing.T) {
	block := make(chan struct{})
	defer close(block)

	start := time.Now()
	err := runStopSteps(50*time.Millisecond, []stopStep{
		{name: "hangs", run: func() error {
			<-block

			return nil
		}},
		{name: "after", run: func() error { return errors.New("after_err") }},
	})

	require.Less(t, time.Since(start), 5*time.Second)
	require.ErrorContains(t, err, "hangs")
	require.ErrorContains(t, err, "after_err")
}

func TestStopStepPanicIsAnError(t *testing.T) {
	err := runStopSteps(time.Second, []stopStep{
		{name: "panics", run: func() error { panic("boom") }},
	})

	require.ErrorContains(t, err, "panics")
	require.ErrorContains(t, err, "boom")
}
