// Package schedule lets only one replica run a scheduled job. The other replicas skip the job. Each
// schedule has one lease row that the Go and Java services share. The row records the holder and
// the start of the last run. No critical event goes through this package.
package schedule

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"time"
)

// DigestWorkspace is the lease of the workspace digest, scheduled or made on request.
const DigestWorkspace = "digest:workspace"

// LearningTrain is the lease of the scheduled learning run.
const LearningTrain = "learning:train"

// Retention is the lease of the event retention purge.
const Retention = "retention"

const (
	// storeTimeout is the time limit for one acquire or release.
	storeTimeout = 5 * time.Second
	// maxPoll is the maximum wait between two reads of a lease.
	maxPoll = time.Minute
	// pollsPerInterval is the number of times that a schedule reads its lease in one interval.
	pollsPerInterval = 10
)

// Store keeps the leases. MemoryStore and PostgresStore implement it. The store uses its own clock
// for all times. Thus a difference between replica clocks has no effect.
type Store interface {
	// Acquire gives the lease name to holder for ttl and records the start of a run. It returns false
	// if a lease is still active, or if the last run started less than minGap ago.
	Acquire(ctx context.Context, name, holder string, ttl, minGap time.Duration) (bool, error)
	// Release ends the lease of holder. It does nothing if holder does not have the lease.
	Release(ctx context.Context, name, holder string) error
}

// Take gets the lease name for a new holder. If ok is true, run the job and then call release.
// Without a release, the lease ends after ttl. release also operates after ctx stops.
func Take(ctx context.Context, s Store, name string, ttl, minGap time.Duration) (release func() error, ok bool, err error) {
	var b [12]byte
	if _, err := rand.Read(b[:]); err != nil {
		return nil, false, fmt.Errorf("name the lease holder: %w", err)
	}
	holder := hex.EncodeToString(b[:])
	acquireCtx, cancel := context.WithTimeout(ctx, storeTimeout)
	defer cancel()
	ok, err = s.Acquire(acquireCtx, name, holder, ttl, minGap)
	if err != nil || !ok {
		return nil, false, err
	}
	return func() error {
		releaseCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), storeTimeout)
		defer cancel()
		return s.Release(releaseCtx, name, holder)
	}, true, nil
}

// PollEvery gives the time between two reads of a lease for this interval. The time is short. Thus a
// read that is a little early does not lose a full interval.
func PollEvery(interval time.Duration) time.Duration {
	poll := interval / pollsPerInterval
	if poll > maxPoll {
		return maxPoll
	}
	if poll <= 0 {
		return interval
	}
	return poll
}
