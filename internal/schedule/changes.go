// ABOUTME: Moves or cancels one ordinary shower without editing calendar events.
// ABOUTME: Uses the decision time to keep future changes out of historical replay.

package schedule

import (
	"slices"
	"time"
)

const PostponedDuration = 2 * time.Hour

// Change subtracts one shower during [Start, End). An optional To adds one
// back for two hours. Both effects share an ID and a single restoration time.
type Change struct {
	ID      int64     `json:"id"`
	Created time.Time `json:"created"`
	Start   time.Time `json:"start"`
	End     time.Time `json:"end"`
	To      time.Time `json:"to,omitzero"`
	Retired time.Time `json:"-"`
}

func (c Change) Expiry() time.Time {
	if c.To.IsZero() {
		return c.End
	}
	return c.To.Add(PostponedDuration)
}

func (c Change) Known(now time.Time) bool {
	return !now.Before(c.Created) && now.Before(c.Expiry()) && (c.Retired.IsZero() || now.Before(c.Retired))
}

// Ordinary returns the number of unmodified showers still available to move.
func (r Rules) Ordinary(at, now time.Time, in Inputs) int {
	return r.adjusted(r.Floor(at, in), at, now, in, false).Showers
}

// Planned includes temporary reservations known at decision time now.
func (r Rules) Planned(at, now time.Time, in Inputs) Need {
	return r.adjusted(r.Floor(at, in), at, now, in, true)
}

func (r Rules) adjusted(n Need, at, now time.Time, in Inputs, all bool) Need {
	base := n.Showers
	if all {
		for _, x := range in.Extras {
			if x.Known(now) && !at.Before(x.Start) && at.Before(x.End) && x.Target > n.Showers {
				n = Need{Showers: x.Target, Reason: "docce extra"}
			}
		}
	}
	for _, c := range in.Changes {
		if !c.Known(now) {
			continue
		}
		if base > 0 && !at.Before(c.Start) && at.Before(c.End) {
			base--
			n.Showers--
			n.Reason = "riserva ridotta"
		}
		if all && !c.To.IsZero() && !at.Before(c.To) && at.Before(c.Expiry()) {
			n.Showers++
			n.Reason = "doccia posticipata"
		}
	}
	return n
}

// Boundaries calls visit at every upcoming change known at now.
func (in Inputs) Boundaries(now time.Time, visit func(time.Time)) {
	emit := func(t time.Time) {
		if t.After(now) {
			visit(t)
		}
	}
	for _, x := range in.Extras {
		if x.Known(now) {
			emit(x.Start)
			emit(x.End)
		}
	}
	for _, c := range in.Changes {
		if c.Known(now) {
			emit(c.Start)
			emit(c.End)
			if !c.To.IsZero() {
				emit(c.To)
				emit(c.Expiry())
			}
		}
	}
}

func (in Inputs) NextBoundary(now time.Time) time.Time {
	var next time.Time
	in.Boundaries(now, func(t time.Time) {
		if next.IsZero() || t.Before(next) {
			next = t
		}
	})
	return next
}

// Edges includes exact event and home-switch times between wall-clock minutes.
// Walking real minutes preserves both occurrences of a repeated local hour.
func (r Rules) Edges(start, end time.Time, in Inputs) []time.Time {
	edges := []time.Time{start, end}
	add := func(t time.Time) {
		if t.After(start) && t.Before(end) {
			edges = append(edges, t.In(r.Loc()))
		}
	}
	for _, iv := range in.AtHome {
		add(iv.Start)
		add(iv.End)
	}
	for _, ev := range in.Events {
		add(ev.Start)
		add(ev.End)
	}
	for _, change := range in.Changes {
		add(change.Start)
		add(change.End)
	}
	for t := start.Truncate(time.Minute).Add(time.Minute); t.Before(end); t = t.Add(time.Minute) {
		local := t.In(r.Loc())
		c := clockOf(local)
		_, previous := local.Add(-time.Minute).Zone()
		_, offset := local.Zone()
		if previous != offset || (c.Minute == 0 && c.Hour%12 == 0) || c == r.Day.Start || c == r.Day.End || c == r.Night.Start || c == r.Night.End {
			add(local)
		}
	}
	slices.SortFunc(edges, time.Time.Compare)
	return slices.CompactFunc(edges, time.Time.Equal)
}

// Peak checks the full interval, including off-grid changes of demand.
func (r Rules) Peak(start, end, now time.Time, in Inputs) int {
	// An unrelated ordinary increase never invalidates an existing extra
	// request. Check the full window only when an edit overlaps it.
	peak := r.Planned(start, now, in).Showers
	overlap := slices.ContainsFunc(in.Changes, func(c Change) bool {
		return c.Known(now) && ((c.Start.Before(end) && c.End.After(start)) ||
			(!c.To.IsZero() && c.To.Before(end) && c.Expiry().After(start)))
	})
	if !overlap {
		return peak
	}
	for _, at := range r.Edges(start, end, in) {
		if at.Before(end) {
			peak = max(peak, r.Planned(at, now, in).Showers)
		}
	}
	in.Boundaries(now, func(at time.Time) {
		if at.After(start) && at.Before(end) {
			peak = max(peak, r.Planned(at, now, in).Showers)
		}
	})
	return peak
}
