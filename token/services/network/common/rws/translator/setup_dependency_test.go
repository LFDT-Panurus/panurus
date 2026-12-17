/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package translator_test

import (
	"testing"

	"github.com/LFDT-Panurus/panurus/token/services/network/common/rws/keys"
	"github.com/LFDT-Panurus/panurus/token/services/network/common/rws/translator"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/errors"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type recordingRWSet struct {
	state map[string][]byte
	reads []string
	errOn map[string]error
}

func (r *recordingRWSet) SetState(_, key string, value []byte) error {
	r.state[key] = value

	return nil
}

func (r *recordingRWSet) GetState(_, key string) ([]byte, error) {
	r.reads = append(r.reads, key)
	if err, ok := r.errOn[key]; ok {
		return nil, err
	}

	return r.state[key], nil
}

func (r *recordingRWSet) DeleteState(_, key string) error {
	delete(r.state, key)

	return nil
}

func TestAddNoPublicParamsDependency(t *testing.T) {
	kt := &keys.Translator{}
	setupKey, err := kt.CreateSetupKey()
	require.NoError(t, err)
	setupHashKey, err := kt.CreateSetupHashKey()
	require.NoError(t, err)

	t.Run("succeeds on fresh ledger and reads both setup key and setup-hash key", func(t *testing.T) {
		rws := &recordingRWSet{state: map[string][]byte{}}
		tr := translator.New("tx1", translator.NewRWSetWrapper(rws, "ns", "tx1"), kt)

		require.NoError(t, tr.AddNoPublicParamsDependency())
		assert.Equal(t, []string{setupKey, setupHashKey}, rws.reads)
	})

	t.Run("rejects when setup key already exists (including legacy ledger without hash key)", func(t *testing.T) {
		rws := &recordingRWSet{state: map[string][]byte{setupKey: []byte("existing-pp")}}
		tr := translator.New("tx1", translator.NewRWSetWrapper(rws, "ns", "tx1"), kt)

		err := tr.AddNoPublicParamsDependency()
		require.Error(t, err)
		assert.Contains(t, err.Error(), "already exists")
	})

	t.Run("rejects when setup-hash key already exists", func(t *testing.T) {
		rws := &recordingRWSet{state: map[string][]byte{setupHashKey: []byte("existing-hash")}}
		tr := translator.New("tx1", translator.NewRWSetWrapper(rws, "ns", "tx1"), kt)

		err := tr.AddNoPublicParamsDependency()
		require.Error(t, err)
		assert.Contains(t, err.Error(), "already exists")
	})

	t.Run("fails closed on ledger read error", func(t *testing.T) {
		rws := &recordingRWSet{
			state: map[string][]byte{},
			errOn: map[string]error{setupHashKey: errors.New("state db down")},
		}
		tr := translator.New("tx1", translator.NewRWSetWrapper(rws, "ns", "tx1"), kt)

		err := tr.AddNoPublicParamsDependency()
		require.Error(t, err)
		assert.Contains(t, err.Error(), "state db down")
	})
}
