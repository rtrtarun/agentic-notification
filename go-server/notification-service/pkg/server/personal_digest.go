package server

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/agentpulse/notification-service/pkg/attention"
	"github.com/agentpulse/notification-service/pkg/event"
	"github.com/agentpulse/notification-service/pkg/preferences"
	"github.com/agentpulse/notification-service/pkg/recipients"
	"github.com/agentpulse/notification-service/pkg/util"
)

// queryDeliver is the query value that asks to send a personal digest now.
const queryDeliver = "deliver"

// personalDigestSender lets the personal digest runner use the recipient service. It maps both
// "switch off" and "no dispatcher" to attention.ErrDeliveryOff, so the runner skips the run.
type personalDigestSender struct{ personal *recipients.Personal }

// Available implements attention.DigestSender.
func (p personalDigestSender) Available() error {
	if err := p.personal.Available(); err != nil {
		return attention.ErrDeliveryOff
	}
	return nil
}

// Send implements attention.DigestSender.
func (p personalDigestSender) Send(ctx context.Context, userID, digestID, title, body string, channels []string) ([]string, error) {
	return p.personal.SendDigest(ctx, userID, digestID, title, body, channels)
}

// initPersonalDigests builds the runner of the personal digests. Call it after initAuth,
// initAttention, initFeedback and initRecipients. Without accounts there are no people, so there
// is no runner.
func (s *Server) initPersonalDigests() {
	if s.accounts == nil || s.personal == nil || s.preferences == nil || s.digests == nil {
		return
	}
	var store attention.ScheduleStore = attention.NewMemoryScheduleStore()
	if s.sqlDB != nil {
		store = attention.NewPostgresScheduleStore(s.sqlDB)
	}
	never := func(actor string, e event.Event) bool { return s.overrides != nil && s.overrides.NeverFor(actor, e) }
	s.personalDigests = attention.NewPersonalRunner(store, s.digests, s.preferences, s.accounts, personalDigestSender{s.personal}, never, s.logger)
}

// generatePersonalDigest is POST /api/digests/generate?scope=me. Any signed-in person may make
// their own. It is stored and readable. With deliver=true it is also sent now to the channels of
// the person's digest schedule.
func (s *Server) generatePersonalDigest(w http.ResponseWriter, r *http.Request) {
	id, actor, ok := s.person(w, r)
	if !ok {
		return
	}
	deliver := r.URL.Query().Get(queryDeliver) == "true"
	if deliver && !s.checkDigestDelivery(w, id) {
		return
	}
	prefs, _, err := s.preferences.GetFor(r.Context(), id)
	if err != nil {
		s.attentionFailure(w, r, err)
		return
	}
	exclude := func(e event.Event) bool { return prefs.Muted(e) || s.overrides.NeverFor(actor, e) }
	d, made, err := s.digests.GenerateFor(r.Context(), actor, id, exclude)
	if err != nil {
		s.attentionFailure(w, r, err)
		return
	}
	if !made {
		util.WriteJSON(w, http.StatusOK, map[string]any{"generated": false, "digest": nil})
		return
	}
	body := map[string]any{"generated": true, "digest": d}
	if deliver {
		queued, err := s.personal.SendDigest(r.Context(), id, d.ID, "Your attention digest: "+d.Title, attention.Message(d), prefs.Digest.Channels)
		if err != nil {
			// The digest is stored and readable, so the answer is still 201. It says that nothing was sent.
			s.logFor(r.Context()).Error("send personal digest failed", "digest", d.ID, "error", err)
			queued = []string{}
		}
		body["delivered"] = queued
	}
	util.WriteJSON(w, http.StatusCreated, body)
}

// checkDigestDelivery answers 409, 503 or 429 and returns false when the person cannot send a
// digest now. The limit counts only a request that passed the switches.
func (s *Server) checkDigestDelivery(w http.ResponseWriter, userID string) bool {
	err := s.personal.Available()
	var tooSoon *recipients.TooSoonError
	if err == nil {
		err = s.personal.ReserveDigest(userID)
	}
	switch {
	case err == nil:
		return true
	case errors.Is(err, recipients.ErrOff):
		util.WriteJSON(w, http.StatusConflict, util.ErrorResponse{Error: err.Error()})
	case errors.Is(err, recipients.ErrNoDispatcher):
		util.WriteJSON(w, http.StatusServiceUnavailable, util.ErrorResponse{Error: err.Error()})
	case errors.As(err, &tooSoon):
		w.Header().Set("Retry-After", strconv.Itoa(tooSoon.RetryAfterSeconds))
		util.WriteJSON(w, http.StatusTooManyRequests, util.ErrorResponse{Error: err.Error()})
	default:
		util.WriteJSON(w, http.StatusInternalServerError, util.ErrorResponse{Error: errInternal})
	}
	return false
}

// syncDigestSchedule makes the schedule row agree with saved preferences. It reports false, after
// it wrote the answer, when the row could not be saved.
func (s *Server) syncDigestSchedule(w http.ResponseWriter, r *http.Request, userID string, saved preferences.Preferences) bool {
	if s.personalDigests == nil {
		return true
	}
	if err := s.personalDigests.Sync(r.Context(), userID, saved); err != nil {
		s.logFor(r.Context()).Error("save digest schedule failed", "error", err)
		util.WriteJSON(w, http.StatusInternalServerError, util.ErrorResponse{Error: errInternal})
		return false
	}
	return true
}

// digestNextDue returns the next due time of a person, or nil when they have no schedule.
func (s *Server) digestNextDue(ctx context.Context, userID string) (*time.Time, error) {
	if s.personalDigests == nil {
		return nil, nil
	}
	at, ok, err := s.personalDigests.NextDue(ctx, userID)
	if err != nil || !ok {
		return nil, err
	}
	return &at, nil
}
