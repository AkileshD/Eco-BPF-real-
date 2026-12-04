package search

import "sync"

// CacheSize bounds the result cache of rankCached (entries, one per query and limit).
const CacheSize = 512

// rankCached is the "Cached" variant: rankOptimized plus a result cache keyed by the
// query text and limit. A repeated query costs a map lookup and a copy. The cache
// belongs to the Corpus, so a reseed (a new Corpus) starts with an empty one.
//
// go:noinline keeps it a frame of its own in every build, so EcoBPF can name it.
//
//go:noinline
func rankCached(c *Corpus, query string, limit int) []Result {
	key := cacheKey{query, limit}
	if rs, ok := c.cache.get(key); ok {
		return rs
	}
	rs := rankOptimized(c, query, limit)
	c.cache.put(key, rs)
	return rs
}

type cacheKey struct {
	query string
	limit int
}

// resultCache is a bounded map. When it is full the oldest entry goes (first in,
// first out): simple, and enough for a demo whose queries repeat a lot.
type resultCache struct {
	mu    sync.Mutex
	max   int
	m     map[cacheKey][]Result
	order []cacheKey // insertion order, oldest first
}

func newResultCache(max int) *resultCache {
	return &resultCache{max: max, m: map[cacheKey][]Result{}}
}

// get returns a copy, so a caller can never change what is cached.
func (rc *resultCache) get(k cacheKey) ([]Result, bool) {
	rc.mu.Lock()
	defer rc.mu.Unlock()
	rs, ok := rc.m[k]
	if !ok {
		return nil, false
	}
	return append([]Result(nil), rs...), true
}

func (rc *resultCache) put(k cacheKey, rs []Result) {
	rc.mu.Lock()
	defer rc.mu.Unlock()
	if _, ok := rc.m[k]; ok || rc.max <= 0 {
		return
	}
	if len(rc.order) >= rc.max {
		delete(rc.m, rc.order[0])
		rc.order = rc.order[1:]
	}
	rc.m[k] = append([]Result(nil), rs...)
	rc.order = append(rc.order, k)
}

// len is the number of cached entries.
func (rc *resultCache) len() int {
	rc.mu.Lock()
	defer rc.mu.Unlock()
	return len(rc.m)
}
