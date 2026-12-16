/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package cache_test

import (
	"strconv"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/LFDT-Panurus/panurus/token/services/utils/cache"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSecondChanceAddGetDelete(t *testing.T) {
	t.Parallel()
	c := cache.NewSecondChanceCache[int](4, 1)

	_, ok := c.Get("a")
	assert.False(t, ok)

	c.Add("a", 1)
	v, ok := c.Get("a")
	assert.True(t, ok)
	assert.Equal(t, 1, v)

	c.Add("a", 2)
	v, _ = c.Get("a")
	assert.Equal(t, 2, v)

	c.Delete("a")
	_, ok = c.Get("a")
	assert.False(t, ok)
}

func TestSecondChanceEvictsWhenFull(t *testing.T) {
	t.Parallel()
	c := cache.NewSecondChanceCache[int](3, 1)
	for i := range 3 {
		c.Add(strconv.Itoa(i), i)
	}
	c.Add("new", 99)

	present := 0
	for _, k := range []string{"0", "1", "2", "new"} {
		if _, ok := c.Get(k); ok {
			present++
		}
	}
	assert.Equal(t, 3, present)
	_, ok := c.Get("new")
	assert.True(t, ok)
}

func TestSecondChanceKeepsReferenced(t *testing.T) {
	t.Parallel()
	c := cache.NewSecondChanceCache[int](3, 1)
	c.Add("a", 1)
	c.Add("b", 2)
	c.Add("c", 3)
	// Reference a and c; b is the only unreferenced entry.
	c.Get("a")
	c.Get("c")

	c.Add("d", 4)

	_, ok := c.Get("b")
	assert.False(t, ok, "unreferenced entry must be evicted")
	for _, k := range []string{"a", "c", "d"} {
		_, ok := c.Get(k)
		assert.True(t, ok, k)
	}
}

func TestSecondChanceAllReferencedStillEvicts(t *testing.T) {
	t.Parallel()
	c := cache.NewSecondChanceCache[int](2, 1)
	c.Add("a", 1)
	c.Add("b", 2)
	c.Get("a")
	c.Get("b")

	c.Add("c", 3)

	_, ok := c.Get("c")
	assert.True(t, ok)
	present := 0
	for _, k := range []string{"a", "b"} {
		if _, ok := c.Get(k); ok {
			present++
		}
	}
	assert.Equal(t, 1, present)
}

func TestSecondChanceDeletedSlotReclaimed(t *testing.T) {
	t.Parallel()
	c := cache.NewSecondChanceCache[int](2, 1)
	c.Add("a", 1)
	c.Add("b", 2)
	c.Delete("a")
	c.Get("b")

	// The stale slot of "a" is reclaimed without evicting the referenced "b".
	c.Add("c", 3)

	_, ok := c.Get("b")
	assert.True(t, ok)
	_, ok = c.Get("c")
	assert.True(t, ok)
}

func TestSecondChanceSizeAndBufferClamped(t *testing.T) {
	t.Parallel()
	c := cache.NewSecondChanceCache[int](0, 0)
	c.Add("a", 1)
	c.Add("b", 2)
	_, ok := c.Get("b")
	assert.True(t, ok)

	c = cache.NewSecondChanceCache[int](2, 10)
	for i := range 5 {
		c.Add(strconv.Itoa(i), i)
	}
	_, ok = c.Get("4")
	assert.True(t, ok)
}

func TestSecondChanceGetOrLoad(t *testing.T) {
	t.Parallel()
	c := cache.NewSecondChanceCache[string](4, 1)

	v, hit, err := c.GetOrLoad("k", func() (string, error) { return "v", nil })
	require.NoError(t, err)
	assert.False(t, hit)
	assert.Equal(t, "v", v)

	v, hit, err = c.GetOrLoad("k", func() (string, error) {
		t.Fatal("loader must not run on a hit")

		return "", nil
	})
	require.NoError(t, err)
	assert.True(t, hit)
	assert.Equal(t, "v", v)
}

func TestSecondChanceGetOrLoadError(t *testing.T) {
	t.Parallel()
	c := cache.NewSecondChanceCache[string](4, 1)
	boom := assert.AnError

	v, hit, err := c.GetOrLoad("k", func() (string, error) { return "x", boom })
	require.ErrorIs(t, err, boom)
	assert.False(t, hit)
	assert.Empty(t, v)

	_, ok := c.Get("k")
	assert.False(t, ok, "failed load must not be cached")
}

func TestSecondChanceGetOrLoadSingleflight(t *testing.T) {
	t.Parallel()
	c := cache.NewSecondChanceCache[int](4, 1)

	var calls atomic.Int32
	release := make(chan struct{})
	const n = 16
	var started, done sync.WaitGroup
	started.Add(n)
	done.Add(n)
	for range n {
		go func() {
			defer done.Done()
			started.Done()
			v, _, err := c.GetOrLoad("k", func() (int, error) {
				calls.Add(1)
				<-release

				return 7, nil
			})
			assert.NoError(t, err)
			assert.Equal(t, 7, v)
		}()
	}
	started.Wait()
	close(release)
	done.Wait()

	// Late goroutines may hit the cache; the loader never runs more than the collapsed calls allow.
	assert.GreaterOrEqual(t, calls.Load(), int32(1))
	assert.Less(t, calls.Load(), int32(n))
}

func TestSecondChanceConcurrent(t *testing.T) {
	t.Parallel()
	c := cache.NewSecondChanceCache[int](8, 2)

	var wg sync.WaitGroup
	for g := range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range 200 {
				k := strconv.Itoa((g + i) % 20)
				c.Add(k, i)
				c.Get(k)
				if i%7 == 0 {
					c.Delete(k)
				}
			}
		}()
	}
	wg.Wait()
}
