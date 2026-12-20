// ABOUTME: Builds today's and tomorrow's ordinary shower windows on the local calendar.
// ABOUTME: Validates a single cancellation or postponement against the current schedule.

package engine

import (
	"context"
	"errors"
	"time"

	"github.com/maroffo/acquacalda/internal/schedule"
	"github.com/maroffo/acquacalda/internal/store"
)

type ShowerWindow struct {
	Start     time.Time `json:"start"`
	End       time.Time `json:"end"`
	Remaining int       `json:"remaining"`
	Total     int       `json:"total"`
}

type Agenda struct {
	Windows []ShowerWindow    `json:"windows"`
	Changes []schedule.Change `json:"changes"`
}

type ChangePlan struct {
	Forecast *Forecast `json:"forecast,omitempty"`
	schedule.Change
	Before  int        `json:"before"`
	After   int        `json:"after"`
	Target  int        `json:"target"`
	Issue   string     `json:"issue,omitempty"`
	ReadyAt *time.Time `json:"ready_at,omitempty"`
}

var ErrScheduleChanged = errors.New("programma cambiato, aggiorna le fasce")

// Use local dates, not 24-hour days. Split a continuous daytime window at noon
// so a morning exception never removes the evening reserve.
func ShowerAgenda(ctx context.Context, d Deps, now time.Time) (Agenda, error) {
	rules := Params(d.Config, d.Location).Rules
	loc := rules.Loc()
	y, m, day := now.In(loc).Date()
	first := time.Date(y, m, day, 0, 0, 0, 0, loc)
	end := first.AddDate(0, 0, 2)
	in, _, err := d.inputs(ctx, first.AddDate(0, 0, -1), end)
	if err != nil {
		return Agenda{}, err
	}
	out := Agenda{Windows: []ShowerWindow{}, Changes: []schedule.Change{}}
	for _, c := range in.Changes {
		if c.Known(now) {
			out.Changes = append(out.Changes, c)
		}
	}
	var current ShowerWindow
	edges := rules.Edges(first, end, in)
	for i, t := range edges[:len(edges)-1] {
		need := rules.Floor(t, in)
		if need.Showers == 0 {
			continue
		}
		left := rules.Ordinary(t, now, in)
		total := rules.Planned(t, now, in).Showers
		if !t.Equal(current.End) || current.Remaining != left || (t.Hour()%12 == 0 && t.Minute() == 0 && t.Second() == 0) {
			if current.End.After(now) {
				out.Windows = append(out.Windows, current)
			}
			current = ShowerWindow{Start: t, Remaining: left, Total: total}
		}
		current.End = edges[i+1]
	}
	if current.End.After(now) {
		out.Windows = append(out.Windows, current)
	}
	for i, w := range out.Windows {
		if now.After(w.Start) {
			out.Windows[i].Total = rules.Planned(now, now, in).Showers
		}
	}
	return out, nil
}

// PlanChange must run again at confirmation. Check the original interval and
// remaining count together, so stale requests cannot subtract twice.
func PlanChange(ctx context.Context, d Deps, c schedule.Change, remaining int, dec *Decision, saved store.Estimate) (ChangePlan, error) {
	now := c.Created
	x := ChangePlan{Change: c}
	a, err := ShowerAgenda(ctx, d, now)
	if err != nil {
		return x, err
	}
	found := false
	for _, w := range a.Windows {
		if w.Start.Equal(c.Start) && w.End.Equal(c.End) && w.Remaining == remaining && remaining > 0 {
			found = true
			x.Before = w.Total
			x.After = w.Total - 1
			break
		}
	}
	if !found {
		return x, ErrScheduleChanged
	}
	if c.To.IsZero() {
		return x, nil
	}
	p := Params(d.Config, d.Location)
	in, manual, err := d.inputs(ctx, now.AddDate(0, 0, -1), c.Expiry().Add(p.Horizon+time.Second))
	if err != nil {
		return x, err
	}
	in.Changes = append(in.Changes, c)
	x.Target = p.Rules.Planned(c.To, now, in).Showers
	saved, inlet, issue := projectionStart(p, in, now, c.To, c.Expiry(), dec, saved)
	if issue != "" {
		x.Issue = issue
		return x, nil
	}
	slot := schedule.Extra{Start: c.To, End: c.Expiry(), Target: x.Target}
	x.ReadyAt = forecast(p, saved, inlet, in, manual, slot).ready
	if x.ReadyAt == nil {
		x.Issue = "timeout"
	}
	return x, nil
}
