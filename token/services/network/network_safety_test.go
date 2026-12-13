/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package network_test

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"
	"testing"

	"github.com/LFDT-Panurus/panurus/token/services/network"
	"github.com/LFDT-Panurus/panurus/token/services/network/driver"
	"github.com/LFDT-Panurus/panurus/token/services/network/mocks"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestProvider_NoCacheKeyCollision(t *testing.T) {
	t.Parallel()
	p := network.NewProvider(nil)
	d := &mocks.Driver{}
	d.NewStub = func(net, ch string) (driver.Network, error) {
		mn := &mocks.Network{}
		mn.NameReturns(net)
		mn.ChannelReturns(ch)

		return mn, nil
	}
	p.RegisterDriver(d)

	n1, err := p.GetNetwork("ab", "c")
	require.NoError(t, err)
	n2, err := p.GetNetwork("a", "bc")
	require.NoError(t, err)

	assert.NotSame(t, n1, n2)
	assert.Equal(t, "ab", n1.Name())
	assert.Equal(t, "c", n1.Channel())
	assert.Equal(t, "a", n2.Name())
	assert.Equal(t, "bc", n2.Channel())
	assert.Equal(t, 2, d.NewCallCount())
}

func TestProvider_ConcurrentRegisterDriverAndGetNetwork(t *testing.T) {
	t.Parallel()
	p := network.NewProvider(nil)

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for range 50 {
			d := &mocks.Driver{}
			d.NewReturns(nil, errors.New("unsupported"))
			p.RegisterDriver(d)
		}
	}()
	go func() {
		defer wg.Done()
		for i := range 50 {
			_, _ = p.GetNetwork(fmt.Sprintf("net-%d", i), "ch")
		}
	}()
	wg.Wait()
}

func TestNetwork_NilSafety(t *testing.T) {
	t.Parallel()

	// Envelope.MarshalJSON and UnmarshalJSON on zero-value Envelope must return error, not panic
	var env network.Envelope
	_, err := json.Marshal(&env)
	require.Error(t, err)
	err = json.Unmarshal([]byte(`"AQID"`), &env)
	require.Error(t, err)

	// Broadcast with typed-nil *Envelope or zero-value *Envelope must return error, not panic
	mn := &mocks.Network{}
	n := network.NewNetwork(mn, nil)
	var nilEnv *network.Envelope
	err = n.Broadcast(context.Background(), nilEnv)
	require.Error(t, err)
	err = n.Broadcast(context.Background(), &env)
	require.Error(t, err)

	// ComputeTxID with nil *TxID must not panic
	mn.ComputeTxIDReturns("tx-generated")
	assert.Equal(t, "tx-generated", n.ComputeTxID(nil))
}
