// Package lru is a small cache that keeps the most recently used
// values and removes the oldest value when it is full.
package lru

import (
	"container/list"
	"sync"
)

// Cache keeps at most a fixed number of values by key. It is safe for
// concurrent use.
type Cache[K comparable, V any] struct {
	max int

	mu    sync.Mutex
	items map[K]*list.Element // the key to its entry in order
	order *list.List          // the entries, the most recent first
}

// entry is one value in the cache.
type entry[K comparable, V any] struct {
	key K
	val V
}

// New makes a cache.
//
//   - size: the most values; less than 1 is 1.
func New[K comparable, V any](size int) *Cache[K, V] {
	return &Cache[K, V]{max: max(size, 1), items: make(map[K]*list.Element), order: list.New()}
}

// Get returns the value of a key, and false if the cache does not have
// it. A found value becomes the most recent.
func (c *Cache[K, V]) Get(key K) (V, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	el, ok := c.items[key]
	if !ok {
		var zero V
		return zero, false
	}
	c.order.MoveToFront(el)
	return el.Value.(*entry[K, V]).val, true
}

// Put adds or replaces the value of a key. If the cache is full, it
// removes the oldest value.
func (c *Cache[K, V]) Put(key K, val V) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if el, ok := c.items[key]; ok {
		el.Value.(*entry[K, V]).val = val
		c.order.MoveToFront(el)
		return
	}
	c.items[key] = c.order.PushFront(&entry[K, V]{key: key, val: val})
	if c.order.Len() > c.max {
		old := c.order.Remove(c.order.Back()).(*entry[K, V])
		delete(c.items, old.key)
	}
}

// Len returns the number of values in the cache.
func (c *Cache[K, V]) Len() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.order.Len()
}
