package recipients

import (
	"context"
	"sync"
	"time"
)

const (
	// SlackCacheTTL is the time for which the process keeps the answer of a Slack lookup.
	SlackCacheTTL = time.Hour
	// maxCachedLookups is the largest number of answers in the cache.
	maxCachedLookups = 10000
)

type cachedID struct {
	id      string
	expires time.Time
}

// cachedLookup keeps each answer for SlackCacheTTL, also the answer "no Slack account". It does
// not keep a failed lookup.
type cachedLookup struct {
	next    SlackLookup
	now     func() time.Time
	mu      sync.Mutex
	entries map[string]cachedID
}

func newCachedLookup(next SlackLookup, now func() time.Time) *cachedLookup {
	if now == nil {
		now = time.Now
	}
	return &cachedLookup{next: next, now: now, entries: map[string]cachedID{}}
}

// ByEmail implements SlackLookup.
func (c *cachedLookup) ByEmail(ctx context.Context, email string) (string, error) {
	c.mu.Lock()
	e, ok := c.entries[email]
	c.mu.Unlock()
	if ok && c.now().Before(e.expires) {
		return e.id, nil
	}
	id, err := c.next.ByEmail(ctx, email)
	if err != nil {
		return "", err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.entries) >= maxCachedLookups {
		clear(c.entries)
	}
	c.entries[email] = cachedID{id: id, expires: c.now().Add(SlackCacheTTL)}
	return id, nil
}
