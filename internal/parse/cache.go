package parse

import (
	"container/list"
	"slices"
	"sync"
	"time"
)

// Cache is a bounded LRU of parse results by kind and title, so re-polled
// RSS items are not parsed again (SPEC §8). Entries expire after a day
// because daily-episode parsing depends on today's date; results are copied
// on read so callers may modify them.
type Cache struct {
	mu    sync.Mutex
	max   int
	ttl   time.Duration
	ll    *list.List
	items map[cacheKey]*list.Element
}

type cacheKey struct{ kind, title string }

type cacheEntry struct {
	key cacheKey
	res *Result // nil: unparsable
	at  time.Time
}

func NewCache(max int) *Cache {
	return &Cache{max: max, ttl: 24 * time.Hour, ll: list.New(), items: map[cacheKey]*list.Element{}}
}

// Series is a cached Series(title).
func (c *Cache) Series(title string) (*Result, bool) { return c.get("series", title, Series) }

// Movie is a cached Movie(title).
func (c *Cache) Movie(title string) (*Result, bool) { return c.get("movie", title, Movie) }

func (c *Cache) get(kind, title string, parse func(string) (*Result, bool)) (*Result, bool) {
	k := cacheKey{kind, title}
	c.mu.Lock()
	if el, ok := c.items[k]; ok {
		e := el.Value.(*cacheEntry)
		if time.Since(e.at) < c.ttl {
			c.ll.MoveToFront(el)
			c.mu.Unlock()
			return e.res.clone(), e.res != nil
		}
		c.ll.Remove(el)
		delete(c.items, k)
	}
	c.mu.Unlock()

	res, _ := parse(title)
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, ok := c.items[k]; !ok {
		c.items[k] = c.ll.PushFront(&cacheEntry{key: k, res: res.clone(), at: time.Now()})
		for c.ll.Len() > c.max {
			old := c.ll.Back()
			c.ll.Remove(old)
			delete(c.items, old.Value.(*cacheEntry).key)
		}
	}
	return res, res != nil
}

func (r *Result) clone() *Result {
	if r == nil {
		return nil
	}
	c := *r
	c.Seasons, c.Episodes, c.Absolute = slices.Clone(r.Seasons), slices.Clone(r.Episodes), slices.Clone(r.Absolute)
	c.SpecialAbsolute, c.Titles, c.Languages = slices.Clone(r.SpecialAbsolute), slices.Clone(r.Titles), slices.Clone(r.Languages)
	return &c
}
