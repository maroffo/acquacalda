// ABOUTME: Authenticated preview, confirmation and restoration of shower changes.
// ABOUTME: Rejects ambiguous requests and serializes edits with extra reservations.

package api

import (
	"errors"
	"net/http"
	"time"

	"github.com/maroffo/acquacalda/internal/engine"
	"github.com/maroffo/acquacalda/internal/schedule"
)

type changeRequest struct {
	Action    string    `json:"action"`
	ID        int64     `json:"id,omitempty"`
	Start     time.Time `json:"start,omitzero"`
	End       time.Time `json:"end,omitzero"`
	Remaining int       `json:"remaining,omitempty"`
	To        time.Time `json:"to,omitzero"`
}

func (s *Server) showers(w http.ResponseWriter, r *http.Request) {
	a, err := engine.ShowerAgenda(r.Context(), s.deps(), s.o.Now())
	if err != nil {
		s.internal(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, a)
}

func (s *Server) changeShower(w http.ResponseWriter, r *http.Request) {
	var req changeRequest
	if err := DecodeJSON(r.Body, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	preview := r.Method == http.MethodPost
	if !preview {
		s.edits.Lock()
		defer s.edits.Unlock()
	}
	now := s.o.Now().Truncate(time.Second)
	ctx := r.Context()
	if req.Action == "restore" {
		if preview || req.ID <= 0 || req.Remaining != 0 || !req.Start.IsZero() || !req.End.IsZero() || !req.To.IsZero() {
			writeError(w, http.StatusBadRequest, "indica solo la modifica da ripristinare")
			return
		}
		ok, err := s.o.Store.RestoreChange(ctx, req.ID, now)
		if err != nil {
			s.internal(w, r, err)
			return
		}
		if !ok {
			writeError(w, http.StatusConflict, "modifica scaduta o già ripristinata")
			return
		}
		s.o.Changed()
		writeJSON(w, http.StatusOK, map[string]int64{"restored": req.ID})
		return
	}
	if req.ID != 0 || req.Start.IsZero() || !req.End.After(req.Start) || req.Remaining < 1 ||
		(req.Action != "postpone" && req.Action != "cancel") ||
		(req.Action == "cancel" && !req.To.IsZero()) ||
		(req.Action == "postpone" && (req.To.Before(req.End) || !req.To.After(now) || req.To.After(now.Add(48*time.Hour)) || req.To.Nanosecond() != 0)) {
		writeError(w, http.StatusBadRequest, "scegli una fascia e, per posticipare, un orario successivo entro 48 ore")
		return
	}
	c := schedule.Change{Created: now, Start: req.Start, End: req.End, To: req.To}
	state, err := s.o.Store.LatestEstimate(ctx)
	if err != nil {
		s.internal(w, r, err)
		return
	}
	dec := s.o.Cache.Current()
	x, err := engine.PlanChange(ctx, s.deps(), c, req.Remaining, dec, state)
	if errors.Is(err, engine.ErrScheduleChanged) {
		writeError(w, http.StatusConflict, err.Error())
		return
	}
	if err != nil {
		s.internal(w, r, err)
		return
	}
	if preview && r.URL.Query().Get("forecast") == "24h" && x.Issue == "" {
		f, err := engine.Forecast24(ctx, s.deps(), now, dec, state, nil, &c)
		if err != nil {
			s.internal(w, r, err)
			return
		}
		x.Forecast = &f
	}
	if !preview {
		if x.Issue != "" && x.Issue != "uncertain" {
			writeJSON(w, http.StatusUnprocessableEntity, x)
			return
		}
		x.ID, err = s.o.Store.AddChange(ctx, c)
		if err != nil {
			s.internal(w, r, err)
			return
		}
		s.o.Changed()
	}
	writeJSON(w, http.StatusOK, x)
}
