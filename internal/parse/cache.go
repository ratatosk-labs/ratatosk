package parse

import (
	"slices"
	"time"

	"github.com/hashicorp/golang-lru/v2/expirable"
)

// Cache is a bounded LRU of parse results by kind and title, so re-polled
// RSS items are not parsed again. Entries expire after a day because
// daily-episode parsing depends on today's date; results are copied on read
// so callers may modify them.
type Cache struct {
	lru *expirable.LRU[cacheKey, *Result] // nil result: unparsable
}

type cacheKey struct{ kind, title string }

func NewCache(max int) *Cache {
	return &Cache{lru: expirable.NewLRU[cacheKey, *Result](max, nil, 24*time.Hour)}
}

// Series is a cached Series(title).
func (c *Cache) Series(title string) (*Result, bool) { return c.get("series", title, Series) }

// Movie is a cached Movie(title).
func (c *Cache) Movie(title string) (*Result, bool) { return c.get("movie", title, Movie) }

func (c *Cache) get(kind, title string, parse func(string) (*Result, bool)) (*Result, bool) {
	k := cacheKey{kind, title}
	if res, ok := c.lru.Get(k); ok {
		return res.clone(), res != nil
	}
	res, _ := parse(title)
	c.lru.Add(k, res.clone())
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
