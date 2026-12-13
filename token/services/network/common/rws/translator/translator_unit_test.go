/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package translator_test

import (
	"context"
	"crypto/sha256"
	"testing"

	"github.com/LFDT-Panurus/panurus/token/services/network/common/rws/keys"
	"github.com/LFDT-Panurus/panurus/token/services/network/common/rws/translator"
	"github.com/LFDT-Panurus/panurus/token/services/network/common/rws/translator/mock"
	token2 "github.com/LFDT-Panurus/panurus/token/token"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type mapRWSet struct {
	state       map[string][]byte
	readKeys    []string
	writtenKeys []string
	getErr      error
}

func newMapRWSet() *mapRWSet {
	return &mapRWSet{state: make(map[string][]byte)}
}

func (m *mapRWSet) SetState(_ string, key string, value []byte) error {
	m.writtenKeys = append(m.writtenKeys, key)
	m.state[key] = append([]byte(nil), value...)

	return nil
}

func (m *mapRWSet) GetState(_ string, key string) ([]byte, error) {
	m.readKeys = append(m.readKeys, key)
	if m.getErr != nil {
		return nil, m.getErr
	}

	return m.state[key], nil
}

func (m *mapRWSet) DeleteState(_ string, key string) error {
	delete(m.state, key)

	return nil
}

type testSetupAction struct{ raw []byte }

func (s *testSetupAction) GetSetupParameters() ([]byte, error) { return s.raw, nil }

func TestTranslator_GraphHidingDoubleSpendBlocked(t *testing.T) {
	t.Parallel()
	rw := newMapRWSet()
	kt := &keys.Translator{}

	action := &mock.TransferAction{}
	action.IsGraphHidingReturns(true)
	action.GetSerialNumbersReturns([]string{"sn-unique-1"})

	tr1 := translator.New("tx1", translator.NewRWSetWrapper(rw, "ns", "tx1"), kt)
	require.NoError(t, tr1.Write(context.Background(), action))

	// Attempting to spend the same serial number a second time must fail.
	tr2 := translator.New("tx2", translator.NewRWSetWrapper(rw, "ns", "tx2"), kt)
	err := tr2.Write(context.Background(), action)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "serial number must not exist")

	// AreTokensSpent must agree that the serial number is spent.
	spent, err := tr2.AreTokensSpent(context.Background(), []string{"sn-unique-1", "sn-unused"}, true)
	require.NoError(t, err)
	assert.Equal(t, []bool{true, false}, spent)
}

func TestTranslator_DuplicateSerialNumberWithinTxRejected(t *testing.T) {
	t.Parallel()
	rw := newMapRWSet()
	kt := &keys.Translator{}

	action := &mock.TransferAction{}
	action.IsGraphHidingReturns(true)
	action.GetSerialNumbersReturns([]string{"sn-dup", "sn-dup"})

	tr := translator.New("tx1", translator.NewRWSetWrapper(rw, "ns", "tx1"), kt)
	err := tr.Write(context.Background(), action)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "duplicate serial number")
	assert.Empty(t, rw.writtenKeys)
}

func TestTranslator_NegativeNumOutputsRejected(t *testing.T) {
	t.Parallel()
	rw := newMapRWSet()
	kt := &keys.Translator{}

	action := &mock.TransferAction{}
	action.NumOutputsReturns(-1)

	tr := translator.New("tx1", translator.NewRWSetWrapper(rw, "ns", "tx1"), kt)
	err := tr.Write(context.Background(), action)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "negative number of outputs")
}

func TestTranslator_NilInputRejected(t *testing.T) {
	t.Parallel()
	rw := newMapRWSet()
	kt := &keys.Translator{}

	action := &mock.TransferAction{}
	action.GetInputsReturns([]*token2.ID{nil})
	action.GetSerializedInputsReturns([][]byte{[]byte("raw")}, nil)

	tr := translator.New("tx1", translator.NewRWSetWrapper(rw, "ns", "tx1"), kt)
	err := tr.Write(context.Background(), action)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "nil input")
}

func TestTranslator_StoreActionMetadataDeterministicAndPreservesErr(t *testing.T) {
	t.Parallel()
	kt := &keys.Translator{}

	// Deterministic write order across runs
	rw := newMapRWSet()
	action := &mock.TransferAction{}
	action.GetMetadataReturns(map[string][]byte{
		"z-key": []byte("z"),
		"a-key": []byte("a"),
		"m-key": []byte("m"),
	})
	tr := translator.New("tx1", translator.NewRWSetWrapper(rw, "ns", "tx1"), kt)
	require.NoError(t, tr.Write(context.Background(), action))

	kA, _ := kt.CreateTransferActionMetadataKey("a-key")
	kM, _ := kt.CreateTransferActionMetadataKey("m-key")
	kZ, _ := kt.CreateTransferActionMetadataKey("z-key")
	assert.Equal(t, []string{kA, kM, kZ}, rw.writtenKeys)

	// Underlying GetState I/O error must be preserved (not masked as "already occupied")
	ioErr := errors.New("ledger I/O failure")
	rwErr := newMapRWSet()
	rwErr.getErr = ioErr
	trErr := translator.New("tx2", translator.NewRWSetWrapper(rwErr, "ns", "tx2"), kt)
	err := trErr.Write(context.Background(), action)
	require.ErrorIs(t, err, ioErr)
}

func TestTranslator_CommitSetupActionAddsReadDependencyAndHash(t *testing.T) {
	t.Parallel()
	rw := newMapRWSet()
	kt := &keys.Translator{}
	ppRaw := []byte("public-params-v1")

	tr := translator.New("tx-setup", translator.NewRWSetWrapper(rw, "ns", "tx-setup"), kt)
	require.NoError(t, tr.Write(context.Background(), &testSetupAction{raw: ppRaw}))

	setupKey, err := kt.CreateSetupKey()
	require.NoError(t, err)
	setupHashKey, err := kt.CreateSetupHashKey()
	require.NoError(t, err)

	// Must read setupKey to create an MVCC read dependency
	assert.Contains(t, rw.readKeys, setupKey)
	assert.Equal(t, ppRaw, rw.state[setupKey])
	expectedHash := sha256.Sum256(ppRaw)
	assert.Equal(t, expectedHash[:], rw.state[setupHashKey])

	// Empty setup parameters must be rejected
	err = tr.Write(context.Background(), &testSetupAction{raw: nil})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "empty setup parameters")
}

func TestHashedKeyTranslator_UnsupportedMethodsReturnError(t *testing.T) {
	t.Parallel()
	hkt := &translator.HashedKeyTranslator{KT: &keys.Translator{}}

	_, err := hkt.TransferActionMetadataKeyPrefix()
	require.Error(t, err)

	_, err = hkt.GetTransferMetadataSubKey("any")
	require.Error(t, err)
}

func TestTranslator_DuplicateNonGraphHidingInputRejectedWithoutMutation(t *testing.T) {
	t.Parallel()
	rw := newMapRWSet()
	kt := &keys.Translator{}

	// Seed the output SN on the ledger so StateMustExist passes for the first occurrence.
	snKey, err := kt.CreateOutputSNKey("prev-tx", 0, []byte("tok0"))
	require.NoError(t, err)
	rw.state[snKey] = translator.NotEmpty

	action := &mock.TransferAction{}
	action.NumOutputsReturns(1)
	action.SerializeOutputAtReturns([]byte("new-out"), nil)
	action.GetInputsReturns([]*token2.ID{{TxId: "prev-tx", Index: 0}, {TxId: "prev-tx", Index: 0}})
	action.GetSerializedInputsReturns([][]byte{[]byte("tok0"), []byte("tok0")}, nil)

	tr := translator.New("tx1", translator.NewRWSetWrapper(rw, "ns", "tx1"), kt)
	err = tr.Write(context.Background(), action)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "duplicate input")
	assert.Empty(t, rw.writtenKeys, "RWSet must not be mutated when duplicate input is rejected")
}

func TestTranslator_DuplicateMetadataKeyAcrossActionsRejected(t *testing.T) {
	t.Parallel()
	kt := &keys.Translator{}

	// Simulate Fabric RWSet semantics where GetState only sees committed ledger state,
	// not uncommitted writes from an earlier action in the same transaction.
	committedOnlyRW := &committedOnlyMapRWSet{committed: map[string][]byte{}}

	action1 := &mock.TransferAction{}
	action1.GetMetadataReturns(map[string][]byte{"shared-key": []byte("v1")})
	action2 := &mock.TransferAction{}
	action2.GetMetadataReturns(map[string][]byte{"shared-key": []byte("v2")})

	tr := translator.New("tx1", translator.NewRWSetWrapper(committedOnlyRW, "ns", "tx1"), kt)
	require.NoError(t, tr.Write(context.Background(), action1))

	err := tr.Write(context.Background(), action2)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "already occupied in this transaction")
}

type committedOnlyMapRWSet struct {
	committed map[string][]byte
	writes    map[string][]byte
}

func (m *committedOnlyMapRWSet) SetState(_ string, key string, value []byte) error {
	if m.writes == nil {
		m.writes = make(map[string][]byte)
	}
	m.writes[key] = append([]byte(nil), value...)

	return nil
}

func (m *committedOnlyMapRWSet) GetState(_ string, key string) ([]byte, error) {
	return m.committed[key], nil
}

func (m *committedOnlyMapRWSet) DeleteState(_ string, key string) error {
	delete(m.writes, key)

	return nil
}
