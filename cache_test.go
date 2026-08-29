package main

import (
	"testing"

	"github.com/ethereum/go-ethereum/common"
)

func TestHashCacheDeduplicatesAndEvictsFIFO(t *testing.T) {
	cache := newHashCache(2)
	h1 := common.HexToHash("0x01")
	h2 := common.HexToHash("0x02")
	h3 := common.HexToHash("0x03")

	if !cache.Add(h1) || !cache.Add(h2) {
		t.Fatal("first insertions should be new")
	}
	if cache.Add(h1) {
		t.Fatal("duplicate insertion should be rejected")
	}
	if got := cache.Len(); got != 2 {
		t.Fatalf("cache length = %d, want 2", got)
	}
	if !cache.Add(h3) {
		t.Fatal("third distinct insertion should be new")
	}
	if cache.Contains(h1) {
		t.Fatal("oldest hash was not evicted")
	}
	if !cache.Contains(h2) || !cache.Contains(h3) {
		t.Fatal("newest hashes should remain cached")
	}
}

func TestZeroCapacityHashCacheDoesNotRetain(t *testing.T) {
	cache := newHashCache(0)
	hash := common.HexToHash("0x01")
	if !cache.Add(hash) {
		t.Fatal("insertion into zero-capacity cache should still report new")
	}
	if cache.Contains(hash) || cache.Len() != 0 {
		t.Fatal("zero-capacity cache retained an entry")
	}
}
