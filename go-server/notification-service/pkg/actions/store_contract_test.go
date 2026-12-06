package actions

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/agentpulse/notification-service/pkg/delivery"
	"github.com/agentpulse/notification-service/pkg/feedback"
)

// contractEnv is a Store plus the probes the contract needs to see what a redeem wrote. The
// memory and PostgreSQL stores run the same contract (postgres_integration_test.go).
type contractEnv struct {
	store Store
	// breakEnqueue makes the enqueue of job fail until heal is called.
	breakEnqueue func(job delivery.Job)
	heal         func()
	// jobs counts the queued jobs with this event id (the callbackId).
	jobs func(eventID string) int
	// signals lists the tenant's feedback rows.
	signals func(tenantID string) []feedback.EventFeedback
}

var contractNow = time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)

func contractJob(callbackID string) delivery.Job {
	return delivery.Job{
		ID: "job-" + callbackID, EventID: callbackID, Channel: delivery.ChannelCallback, Title: "complete",
		Message: `{"callbackId":"` + callbackID + `"}`, Status: delivery.StatusPending,
		NextAttemptAt: contractNow, CreatedAt: contractNow, UpdatedAt: contractNow, TenantID: "acme", RecipientID: "u1",
	}
}

func contractSignal(id string) feedback.EventFeedback {
	return feedback.EventFeedback{ID: id, EventID: "n-1", UserID: "u1", Action: feedback.SignalActed, TaskID: "T-1", CreatedAt: contractNow}
}

func storeContract(t *testing.T, env contractEnv) {
	t.Helper()
	ctx := context.Background()
	s := env.store

	t.Run("a token is redeemed once, with one job and one signal", func(t *testing.T) {
		use := Use{TokenHash: "hash-once", TenantID: "acme"}
		if used, err := s.Used(ctx, "acme", use.TokenHash); err != nil || used {
			t.Fatalf("Used before = %v, %v", used, err)
		}
		if ok, err := s.Redeem(ctx, use, contractJob("cb-once"), contractSignal("fa-once")); err != nil || !ok {
			t.Fatalf("first Redeem = %v, %v", ok, err)
		}
		if used, _ := s.Used(ctx, "acme", use.TokenHash); !used {
			t.Fatal("Used after = false")
		}
		if used, _ := s.Used(ctx, "globex", use.TokenHash); used {
			t.Fatal("Used must not answer for another tenant")
		}
		// A replay, even carrying a different job and signal, changes nothing.
		if ok, err := s.Redeem(ctx, use, contractJob("cb-replay"), contractSignal("fa-replay")); err != nil || ok {
			t.Fatalf("second Redeem = %v, %v, want false", ok, err)
		}
		if env.jobs("cb-once") != 1 || env.jobs("cb-replay") != 0 {
			t.Fatalf("jobs: once=%d replay=%d", env.jobs("cb-once"), env.jobs("cb-replay"))
		}
		rows := env.signals("acme")
		if len(rows) != 1 || rows[0].ID != "fa-once" {
			t.Fatalf("signals = %+v", rows)
		}
	})

	t.Run("twenty concurrent redeems of one token give one job and one signal", func(t *testing.T) {
		use := Use{TokenHash: "hash-race", TenantID: "acme"}
		var wins, errs atomic.Int32
		var wg sync.WaitGroup
		for i := 0; i < 20; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				ok, err := s.Redeem(ctx, use, contractJob("cb-race"), contractSignal("fa-race"))
				switch {
				case err != nil:
					errs.Add(1)
				case ok:
					wins.Add(1)
				}
			}()
		}
		wg.Wait()
		if wins.Load() != 1 || errs.Load() != 0 {
			t.Fatalf("%d winners, %d errors, want exactly one winner", wins.Load(), errs.Load())
		}
		if env.jobs("cb-race") != 1 {
			t.Fatalf("%d jobs, want 1", env.jobs("cb-race"))
		}
		n := 0
		for _, r := range env.signals("acme") {
			if r.ID == "fa-race" {
				n++
			}
		}
		if n != 1 {
			t.Fatalf("%d signals, want 1", n)
		}
	})

	t.Run("a failed enqueue rolls the mark back and the link works again", func(t *testing.T) {
		use := Use{TokenHash: "hash-rollback", TenantID: "acme"}
		job := contractJob("cb-rollback")
		env.breakEnqueue(job)
		if ok, err := s.Redeem(ctx, use, job, contractSignal("fa-rollback")); err == nil || ok {
			t.Fatalf("Redeem with a broken queue = %v, %v, want an error", ok, err)
		}
		if used, _ := s.Used(ctx, "acme", use.TokenHash); used {
			t.Fatal("the token stayed marked used after a failed enqueue")
		}
		for _, r := range env.signals("acme") {
			if r.ID == "fa-rollback" {
				t.Fatal("a signal was recorded although the enqueue failed")
			}
		}
		env.heal()
		if ok, err := s.Redeem(ctx, use, job, contractSignal("fa-rollback")); err != nil || !ok {
			t.Fatalf("Redeem after healing = %v, %v", ok, err)
		}
		if env.jobs("cb-rollback") != 1 {
			t.Fatalf("%d jobs after the retry, want 1", env.jobs("cb-rollback"))
		}
	})

	t.Run("a cancelled context is an error and marks nothing", func(t *testing.T) {
		cctx, cancel := context.WithCancel(ctx)
		cancel()
		use := Use{TokenHash: "hash-cancel", TenantID: "acme"}
		if ok, err := s.Redeem(cctx, use, contractJob("cb-cancel"), contractSignal("fa-cancel")); err == nil || ok || !errors.Is(err, context.Canceled) {
			t.Fatalf("Redeem = %v, %v", ok, err)
		}
		if used, _ := s.Used(ctx, "acme", use.TokenHash); used {
			t.Fatal("a cancelled redeem marked the token")
		}
	})
}

// failingQueue wraps a queue, counts the jobs it accepted and fails the ones it was told to.
type failingQueue struct {
	delivery.Store
	mu     sync.Mutex
	broken map[string]bool
	queued map[string]int
}

func newFailingQueue() *failingQueue {
	return &failingQueue{Store: delivery.NewMemoryStore(), broken: map[string]bool{}, queued: map[string]int{}}
}

func (q *failingQueue) Enqueue(ctx context.Context, j delivery.Job) (bool, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.broken[j.ID] {
		return false, errors.New("queue down")
	}
	ok, err := q.Store.Enqueue(ctx, j)
	if ok {
		q.queued[j.EventID]++
	}
	return ok, err
}

// total is the number of jobs accepted so far.
func (q *failingQueue) total() int {
	q.mu.Lock()
	defer q.mu.Unlock()
	n := 0
	for _, c := range q.queued {
		n += c
	}
	return n
}

func memoryEnv() contractEnv {
	q := newFailingQueue()
	fb := feedback.NewMemoryStore()
	return contractEnv{
		store: NewMemoryStore(q, fb),
		breakEnqueue: func(j delivery.Job) {
			q.mu.Lock()
			q.broken[j.ID] = true
			q.mu.Unlock()
		},
		heal: func() {
			q.mu.Lock()
			q.broken = map[string]bool{}
			q.mu.Unlock()
		},
		jobs: func(id string) int {
			q.mu.Lock()
			defer q.mu.Unlock()
			return q.queued[id]
		},
		signals: func(tenantID string) []feedback.EventFeedback {
			rows, _ := fb.ListTenant(context.Background(), tenantID, feedback.Filter{})
			return rows
		},
	}
}

func TestMemoryStoreContract(t *testing.T) { storeContract(t, memoryEnv()) }

func TestMemoryStoreRollsBackWhenTheSignalCannotBeWritten(t *testing.T) {
	fb := &failingFeedback{TenantStore: feedback.NewMemoryStore(), fail: true}
	q := newFailingQueue()
	s := NewMemoryStore(q, fb)
	ctx := context.Background()
	use := Use{TokenHash: "h", TenantID: "acme"}
	if ok, err := s.Redeem(ctx, use, contractJob("cb-x"), contractSignal("fa-x")); err == nil || ok {
		t.Fatalf("Redeem = %v, %v, want an error", ok, err)
	}
	if used, _ := s.Used(ctx, "acme", "h"); used {
		t.Fatal("the mark stayed after a failed signal")
	}
	fb.fail = false
	// The job already queued is reported, not duplicated, and the retry records the signal.
	if ok, err := s.Redeem(ctx, use, contractJob("cb-x"), contractSignal("fa-x")); err != nil || !ok {
		t.Fatalf("retry = %v, %v", ok, err)
	}
	if q.queued["cb-x"] != 1 {
		t.Fatalf("%d jobs, want 1", q.queued["cb-x"])
	}
}

type failingFeedback struct {
	feedback.TenantStore
	fail bool
}

func (f *failingFeedback) AddTenant(ctx context.Context, tenantID string, e feedback.EventFeedback) (bool, error) {
	if f.fail {
		return false, errors.New("feedback down")
	}
	return f.TenantStore.AddTenant(ctx, tenantID, e)
}
