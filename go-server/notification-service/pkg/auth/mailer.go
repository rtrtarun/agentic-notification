package auth

import (
	"context"
	"errors"
	"log/slog"
	"net/textproto"
	"sync"
	"time"
)

// Mailer sends one plain-text account mail. Account mail is not an event.
// It does not go through the pipeline, the delivery queue or a budget.
type Mailer interface {
	Send(ctx context.Context, to, subject, text string) error
}

const (
	// mailQueueSize is the maximum number of mails that wait. The sender drops more mails.
	mailQueueSize = 100
	// mailTimeout is the time limit for one mail, the account search included.
	mailTimeout = 10 * time.Second
)

// errSend shows that the mail provider failed.
var errSend = errors.New("the mail provider did not accept the message")

type mailJob struct {
	purpose string
	run     func(context.Context) error
}

// MailSender sends account mail after the HTTP answer. It uses one goroutine and a buffer with a limit.
// Close empties the buffer. The logs hold no address and no link.
// The logs also hold no error text from the provider, because that text can contain an address.
type MailSender struct {
	mailer Mailer
	logger *slog.Logger
	cancel context.CancelFunc
	done   chan struct{}

	mu     sync.Mutex
	closed bool
	jobs   chan mailJob
}

// NewMailSender starts the sender. The caller must call Close.
func NewMailSender(mailer Mailer, logger *slog.Logger) *MailSender {
	if logger == nil {
		logger = slog.Default()
	}
	ctx, cancel := context.WithCancel(context.Background())
	m := &MailSender{mailer: mailer, logger: logger, cancel: cancel, done: make(chan struct{}), jobs: make(chan mailJob, mailQueueSize)}
	go m.run(ctx)
	return m
}

func (m *MailSender) run(ctx context.Context) {
	defer close(m.done)
	for job := range m.jobs {
		if ctx.Err() != nil {
			continue // the shutdown time ended; empty the buffer
		}
		jobCtx, cancel := context.WithTimeout(ctx, mailTimeout)
		err := job.run(jobCtx)
		cancel()
		if err != nil {
			m.report(job.purpose, err)
		}
	}
}

func (m *MailSender) report(purpose string, err error) {
	attrs := []any{"purpose", purpose, "stage", "account lookup", "timed_out", errors.Is(err, context.DeadlineExceeded)}
	if errors.Is(err, errSend) {
		attrs[3] = "send"
	}
	var reply *textproto.Error
	if errors.As(err, &reply) {
		attrs = append(attrs, "smtp_code", reply.Code)
	}
	m.logger.Error("account mail failed", attrs...)
}

func (m *MailSender) enqueue(purpose string, run func(context.Context) error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return
	}
	select {
	case m.jobs <- mailJob{purpose: purpose, run: run}:
	default:
		m.logger.Warn("account mail dropped: the queue is full", "purpose", purpose)
	}
}

func (m *MailSender) send(ctx context.Context, to, subject, text string) error {
	if err := m.mailer.Send(ctx, to, subject, text); err != nil {
		return errors.Join(errSend, err)
	}
	return nil
}

// Close stops new mail and waits for the mail in the buffer until the timeout.
// It returns the number of mails that it did not send. You can call it two times.
func (m *MailSender) Close(timeout time.Duration) int {
	m.mu.Lock()
	if !m.closed {
		m.closed = true
		close(m.jobs)
	}
	m.mu.Unlock()
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case <-m.done:
		m.cancel()
		return 0
	case <-timer.C:
		left := len(m.jobs)
		m.cancel()
		return left
	}
}
