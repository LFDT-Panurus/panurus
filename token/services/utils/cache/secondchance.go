/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package cache

import (
	"sync"
	"sync/atomic"

	"golang.org/x/sync/singleflight"
)

// SecondChanceCache is a size-bounded cache with second-chance (CLOCK) eviction and singleflight
// GetOrLoad support.
type SecondChanceCache[T any] struct {
	mu     sync.RWMutex
	m      map[string]T
	policy *secondChanceEviction
	sfg    singleflight.Group
}

// NewSecondChanceCache returns a cache holding at most size entries, evicting buffer of them per
// victim scan once full.
func NewSecondChanceCache[T any](size, buffer int) *SecondChanceCache[T] {
	m := make(map[string]T)

	return &SecondChanceCache[T]{
		m: m,
		policy: newSecondChanceEviction(
			size, buffer,
			func(key string) bool {
				_, ok := m[key]

				return ok
			},
			func(keys []string) {
				for _, k := range keys {
					delete(m, k)
				}
			},
		),
	}
}

func (c *SecondChanceCache[T]) Get(key string) (T, bool) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	v, ok := c.m[key]
	if ok {
		c.policy.touch(key)
	}

	return v, ok
}

func (c *SecondChanceCache[T]) Add(key string, value T) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.m[key] = value
	c.policy.push(key)
}

func (c *SecondChanceCache[T]) Delete(key string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.m, key)
}

// GetOrLoad returns the cached value for key, or loads it via loader on a miss. Concurrent misses
// for the same key are collapsed via singleflight so loader runs once.
func (c *SecondChanceCache[T]) GetOrLoad(key string, loader func() (T, error)) (T, bool, error) {
	if value, ok := c.Get(key); ok {
		return value, true, nil
	}

	res, err, _ := c.sfg.Do(key, func() (any, error) {
		value, loadErr := loader()
		if loadErr != nil {
			return nil, loadErr
		}
		c.Add(key, value)

		return value, nil
	})
	if err != nil {
		var zero T

		return zero, false, err
	}

	return res.(T), false, nil
}

type secondChanceEviction struct {
	slots      []string
	referenced []atomic.Bool
	keySlot    map[string]int
	free       []int
	position   int
	buffer     int
	present    func(string) bool
	evict      func([]string)
}

func newSecondChanceEviction(size, buffer int, present func(string) bool, evict func([]string)) *secondChanceEviction {
	size = max(size, 1)
	buffer = min(max(buffer, 1), size)

	free := make([]int, size)
	for i := range free {
		free[i] = size - 1 - i
	}

	return &secondChanceEviction{
		slots:      make([]string, size),
		referenced: make([]atomic.Bool, size),
		keySlot:    make(map[string]int, size),
		free:       free,
		buffer:     buffer,
		present:    present,
		evict:      evict,
	}
}

func (c *secondChanceEviction) push(key string) {
	if i, ok := c.keySlot[key]; ok {
		c.referenced[i].Store(true)

		return
	}

	if len(c.free) == 0 {
		c.scan()
	}

	i := c.free[len(c.free)-1]
	c.free = c.free[:len(c.free)-1]
	c.slots[i] = key
	c.referenced[i].Store(false)
	c.keySlot[key] = i
}

func (c *secondChanceEviction) touch(key string) {
	if i, ok := c.keySlot[key]; ok {
		c.referenced[i].Store(true)
	}
}

func (c *secondChanceEviction) scan() {
	size := len(c.slots)
	evicted := make([]string, 0, c.buffer)

	for freed := 0; freed < c.buffer; {
		i := c.position
		c.position = (c.position + 1) % size

		key := c.slots[i]
		if _, ok := c.keySlot[key]; !ok {
			continue
		}
		stale := !c.present(key)

		if !stale && c.referenced[i].Load() {
			c.referenced[i].Store(false)

			continue
		}

		delete(c.keySlot, key)
		c.referenced[i].Store(false)
		c.free = append(c.free, i)
		freed++

		if !stale {
			evicted = append(evicted, key)
		}
	}

	if len(evicted) > 0 {
		c.evict(evicted)
	}
}
