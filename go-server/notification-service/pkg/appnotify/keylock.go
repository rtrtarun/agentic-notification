package appnotify

import (
	"context"
	"sync"
)

// keyLock serialises work per key inside one process. A waiter gives up when its context ends.
// An entry is removed when its last holder or waiter leaves, so the map does not grow.
type keyLock struct {
	mu      sync.Mutex
	entries map[string]*lockEntry
}

type lockEntry struct {
	gate chan struct{} // holds one token while the key is locked
	refs int           // holders plus waiters
}

func newKeyLock() *keyLock { return &keyLock{entries: map[string]*lockEntry{}} }

// lock waits for the key and returns the function that releases it.
func (k *keyLock) lock(ctx context.Context, key string) (func(), error) {
	k.mu.Lock()
	e := k.entries[key]
	if e == nil {
		e = &lockEntry{gate: make(chan struct{}, 1)}
		k.entries[key] = e
	}
	e.refs++
	k.mu.Unlock()

	select {
	case e.gate <- struct{}{}:
		return func() {
			<-e.gate
			k.release(key, e)
		}, nil
	case <-ctx.Done():
		k.release(key, e)
		return nil, ctx.Err()
	}
}

func (k *keyLock) release(key string, e *lockEntry) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if e.refs--; e.refs == 0 {
		delete(k.entries, key)
	}
}
