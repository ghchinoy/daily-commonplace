package service

import (
	"container/list"
	"time"
)

const (
	// DefaultCacheMaxEntries is the default maximum number of editions kept in memory.
	DefaultCacheMaxEntries = 32
	// DefaultCacheTTL is the default time-to-live for cached editions.
	DefaultCacheTTL = 24 * time.Hour
	// DefaultRefreshCooldown is the minimum interval between forced refreshes for the same date.
	DefaultRefreshCooldown = 1 * time.Minute
)

type cacheEntry struct {
	key       string
	value     CachedEdition
	expiresAt time.Time
}

// editionCache is a bounded LRU cache with per-entry TTL backed by container/list.
// Callers must hold an external mutex before accessing its methods.
type editionCache struct {
	maxEntries int
	ttl        time.Duration
	order      *list.List
	items      map[string]*list.Element
}

func newEditionCache(maxEntries int, ttl time.Duration) *editionCache {
	if maxEntries <= 0 {
		maxEntries = DefaultCacheMaxEntries
	}
	if ttl <= 0 {
		ttl = DefaultCacheTTL
	}
	return &editionCache{
		maxEntries: maxEntries,
		ttl:        ttl,
		order:      list.New(),
		items:      make(map[string]*list.Element, maxEntries),
	}
}

func (c *editionCache) get(key string, now time.Time) (CachedEdition, bool) {
	elem, ok := c.items[key]
	if !ok {
		return CachedEdition{}, false
	}
	item := elem.Value.(*cacheEntry)
	if !now.Before(item.expiresAt) {
		c.order.Remove(elem)
		delete(c.items, key)
		return CachedEdition{}, false
	}
	c.order.MoveToFront(elem)
	return item.value, true
}

func (c *editionCache) set(key string, value CachedEdition, now time.Time) {
	expiresAt := now.Add(c.ttl)
	if elem, ok := c.items[key]; ok {
		item := elem.Value.(*cacheEntry)
		item.value = value
		item.expiresAt = expiresAt
		c.order.MoveToFront(elem)
		return
	}

	elem := c.order.PushFront(&cacheEntry{
		key:       key,
		value:     value,
		expiresAt: expiresAt,
	})
	c.items[key] = elem

	for c.order.Len() > c.maxEntries {
		oldest := c.order.Back()
		if oldest == nil {
			break
		}
		c.order.Remove(oldest)
		delete(c.items, oldest.Value.(*cacheEntry).key)
	}
}

func (c *editionCache) len() int {
	return c.order.Len()
}
