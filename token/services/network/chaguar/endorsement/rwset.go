/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package endorsement

import (
	"context"

	"github.com/LFDT-Panurus/panurus/token/services/network/common/rws/translator"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/errors"
	"github.com/hyperledger-labs/fabric-smart-client/platform/chaguar"
	fdriver "github.com/hyperledger-labs/fabric-smart-client/platform/fabric/driver"
	sdriver "github.com/hyperledger-labs/fabric-smart-client/platform/view/services/storage/driver"
)

// rwSet interface, used to read from, and write to, a rwset.
type rwSet interface {
	SetState(ctx context.Context, namespace sdriver.Namespace, key sdriver.PKey, value []byte) error
	GetState(ctx context.Context, namespace sdriver.Namespace, key sdriver.PKey, opts ...fdriver.GetStateOpt) ([]byte, error)
	DeleteState(ctx context.Context, namespace sdriver.Namespace, key sdriver.PKey) error
	AddReadAt(ctx context.Context, ns sdriver.Namespace, key sdriver.PKey, version fdriver.RawVersion) error
}

// RWSetWrapper wraps a rwset and a namespace.
type RWSetWrapper struct {
	RWSet     rwSet
	Namespace translator.Namespace
	TxID      translator.TxID
	ppVersion uint64
}

// NewRWSetWrapper returns a new RWSetWrapper instance that binds a read-write set
// to a specific namespace, transaction ID, and public parameters version.
func NewRWSetWrapper(RWSet rwSet, namespace translator.Namespace, txID translator.TxID, ppVersion uint64) *RWSetWrapper {
	return &RWSetWrapper{RWSet: RWSet, Namespace: namespace, TxID: txID, ppVersion: ppVersion}
}

// SetState writes the given key-value pair to the wrapped read-write set
// using the configured namespace.
func (w *RWSetWrapper) SetState(key translator.Key, value translator.Value) error {
	return w.RWSet.SetState(context.Background(), w.Namespace, key, value)
}

// GetState reads the value for the given key from the wrapped read-write set
// using the configured namespace.
func (w *RWSetWrapper) GetState(key translator.Key) (translator.Value, error) {
	return w.RWSet.GetState(context.Background(), w.Namespace, key)
}

// DeleteState marks the given key for deletion in the wrapped read-write set
// using the configured namespace.
func (w *RWSetWrapper) DeleteState(key translator.Key) error {
	return w.RWSet.DeleteState(context.Background(), w.Namespace, key)
}

// StateMustNotExist adds a read dependency to the read-write set asserting
// that the given key does not exist in the configured namespace (version is nil).
func (w *RWSetWrapper) StateMustNotExist(key translator.Key) error {
	return w.RWSet.AddReadAt(context.Background(), w.Namespace, key, nil)
}

// StateMustExist adds a read dependency to the read-write set asserting
// that the given key exists. If version is VersionZero (0), it asserts existence at version 0.
// If version is Latest, it asserts existence at the current public parameters version.
func (w *RWSetWrapper) StateMustExist(key translator.Key, version translator.KeyVersion) error {
	switch version {
	case translator.VersionZero:
		return w.RWSet.AddReadAt(context.Background(), w.Namespace, key, chaguar.MarshalVersion(0))
	case translator.Latest:
		return w.RWSet.AddReadAt(context.Background(), w.Namespace, key, chaguar.MarshalVersion(w.ppVersion))
	default:
		return errors.Errorf("invalid version [%d]", version)
	}
}
