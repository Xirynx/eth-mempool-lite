package main

import (
	"sync"

	"github.com/ethereum/go-ethereum/common"
)

// hashCache is a bounded FIFO set. It is deliberately simple: transaction
// hashes are uniformly distributed, and exact LRU recency is not useful here.
type hashCache struct {
	mu       sync.Mutex
	capacity int
	set      map[common.Hash]struct{}
	queue    []common.Hash
	head     int
}

func newHashCache(capacity int) *hashCache {
	return &hashCache{
		capacity: capacity,
		set:      make(map[common.Hash]struct{}, capacity),
		queue:    make([]common.Hash, 0, capacity),
	}
}

func (c *hashCache) Contains(hash common.Hash) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	_, ok := c.set[hash]
	return ok
}

// Add returns true when hash was newly inserted and false when it was already
// present. The oldest entry is evicted when the configured capacity is reached.
func (c *hashCache) Add(hash common.Hash) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, ok := c.set[hash]; ok {
		return false
	}
	if c.capacity <= 0 {
		return true
	}
	if len(c.set) >= c.capacity {
		oldest := c.queue[c.head]
		delete(c.set, oldest)
		c.head++
		if c.head >= 4096 && c.head*2 >= len(c.queue) {
			copy(c.queue, c.queue[c.head:])
			c.queue = c.queue[:len(c.queue)-c.head]
			c.head = 0
		}
	}
	c.set[hash] = struct{}{}
	c.queue = append(c.queue, hash)
	return true
}

func (c *hashCache) Len() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.set)
}
