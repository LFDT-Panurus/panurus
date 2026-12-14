/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package kvs

import (
	"context"
	"reflect"
	"sync"
)

// Backend interface for key-value storage
type Backend interface {
	Put(ctx context.Context, id string, value any) error
	Get(ctx context.Context, id string, entry any) error
	Delete(ctx context.Context, id string) error
	Close() error
}

// KeyValuePair stores tracking info
type KeyValuePair struct {
	Key   string
	Value any
	Error string
}

// TrackedKVS wraps a Backend and tracks operations
type TrackedKVS struct {
	Backend    Backend
	PutCounter int
	GetCounter int
	PutHistory []KeyValuePair
	GetHistory []KeyValuePair

	mutex sync.RWMutex
}

func NewTrackedMemory() *TrackedKVS {
	backend, err := NewInMemory()
	if err != nil {
		panic(err)
	}

	return &TrackedKVS{
		Backend:    backend,
		PutHistory: []KeyValuePair{},
		GetHistory: []KeyValuePair{},
	}
}

func NewTrackedMemoryFrom(backend Backend) *TrackedKVS {
	return &TrackedKVS{
		Backend:    backend,
		PutHistory: []KeyValuePair{},
		GetHistory: []KeyValuePair{},
	}
}

func (f *TrackedKVS) Put(id string, entry any) error {
	f.mutex.Lock()
	defer f.mutex.Unlock()

	errorMsg := ""
	err := f.Backend.Put(context.Background(), id, entry)
	if err != nil {
		errorMsg = err.Error()
	}
	f.PutCounter++
	f.PutHistory = append(f.PutHistory, KeyValuePair{Key: id, Value: snapshot(entry), Error: errorMsg})

	return err
}

func (f *TrackedKVS) Get(id string, entry any) error {
	f.mutex.Lock()
	defer f.mutex.Unlock()

	f.GetCounter++

	errorMsg := ""
	var e any

	err := f.Backend.Get(context.Background(), id, entry)
	if err != nil {
		errorMsg = err.Error()
	} else {
		e = entry
	}

	f.GetHistory = append(f.GetHistory, KeyValuePair{Key: id, Value: snapshot(e), Error: errorMsg})

	return err
}

// snapshot returns the value to record in the Put/Get history.
//
// Callers commonly reuse a single destination across sequential calls
// (`var v T; kvs.Get(k1, &v); kvs.Get(k2, &v)`), so recording the pointer itself would make
// every history entry alias the same object and retroactively show the data of a later call.
// A pointer is therefore copied into a fresh value of the same type; anything else is recorded
// as it is. The copy is shallow: data reachable through further pointers inside the pointee is
// still shared with the caller.
func snapshot(value any) any {
	rv := reflect.ValueOf(value)
	if rv.Kind() != reflect.Pointer || rv.IsNil() {
		return value
	}
	copied := reflect.New(rv.Type().Elem())
	copied.Elem().Set(rv.Elem())

	return copied.Interface()
}

func (f *TrackedKVS) Delete(id string) error {
	f.mutex.Lock()
	defer f.mutex.Unlock()

	return f.Backend.Delete(context.Background(), id)
}

func (f *TrackedKVS) Close() error {
	f.mutex.Lock()
	defer f.mutex.Unlock()

	return f.Backend.Close()
}

// GetPutCounter returns the number of Put calls recorded so far.
func (f *TrackedKVS) GetPutCounter() int {
	f.mutex.RLock()
	defer f.mutex.RUnlock()

	return f.PutCounter
}

// GetGetCounter returns the number of Get calls recorded so far.
func (f *TrackedKVS) GetGetCounter() int {
	f.mutex.RLock()
	defer f.mutex.RUnlock()

	return f.GetCounter
}

// GetPutHistory returns a shallow copy of the recorded Put history.
func (f *TrackedKVS) GetPutHistory() []KeyValuePair {
	f.mutex.RLock()
	defer f.mutex.RUnlock()

	out := make([]KeyValuePair, len(f.PutHistory))
	copy(out, f.PutHistory)

	return out
}

// GetGetHistory returns a shallow copy of the recorded Get history.
func (f *TrackedKVS) GetGetHistory() []KeyValuePair {
	f.mutex.RLock()
	defer f.mutex.RUnlock()

	out := make([]KeyValuePair, len(f.GetHistory))
	copy(out, f.GetHistory)

	return out
}
