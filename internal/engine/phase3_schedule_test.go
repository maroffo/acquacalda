// ABOUTME: Exercises the schedule and reservation paths with a synthetic forecast.
// ABOUTME: Separates the two-hour manual request from a thermostat-limited charge.

package engine

import (
	"slices"
	"testing"
	"time"

	"github.com/maroffo/acquacalda/internal/config"
	"github.com/maroffo/acquacalda/internal/policy"
	"github.com/maroffo/acquacalda/internal/schedule"
	"github.com/maroffo/acquacalda/internal/store"
	"github.com/maroffo/acquacalda/internal/synth"
)

func TestPhase3CalendarAndReservations(t *testing.T) {
	d, db, dec := phase3Fixture(t)
	start := dec.At
	back := start.Add(5 * time.Hour)
	d.Config.Calendar.VacationTitle = t.Name()
	event := store.Event{Title: t.Name(), Start: start, End: back}
	if err := db.ReplaceEvents(t.Context(), start, back, []store.Event{event}); err != nil {
		t.Fatal(err)
	}
	// A temporary reservation can require preheating before the ordinary
	// floor returns. Use the same validation as the API before comparing.
	at := start.Add(90 * time.Minute)
	x, err := PlanExtra(t.Context(), d, start, at, 2, dec, store.Estimate{})
	if err != nil || x.Issue != "" || x.Total != 2 {
		t.Fatalf("reservation: %v %s", err, x.Issue)
	}
	f, err := Forecast24(t.Context(), d, start, dec, store.Estimate{}, &x.Extra, nil)
	if err != nil {
		t.Fatal(err)
	}
	if p := f.Current.Points[0]; p.Need != 0 || p.NeedReason != schedule.ReasonVacation || p.On {
		t.Fatal("the ordinary program should initially wait")
	}
	assertPreheated(t, f.Current, back, 2)
	assertPreheated(t, f.Proposed, at, 2)
	if pointAt(t, f.Proposed, x.End).Need != 0 || pointAt(t, f.Current, at).Need != 0 {
		t.Fatal("temporary demand leaked into an unrelated window")
	}
	agenda, err := ShowerAgenda(t.Context(), d, start)
	if err != nil || len(agenda.Windows) == 0 || !agenda.Windows[0].Start.Equal(back) {
		t.Fatalf("missing source window: %v", err)
	}
	w := agenda.Windows[0]
	move := schedule.Change{Created: start, Start: w.Start, End: w.End, To: w.End}
	plan, err := PlanChange(t.Context(), d, move, w.Remaining, dec, store.Estimate{})
	if err != nil || plan.Issue != "" || plan.After != 1 || plan.Target != 3 {
		t.Fatalf("postponement: %+v %v", plan, err)
	}
	f, err = Forecast24(t.Context(), d, start, dec, store.Estimate{}, nil, &move)
	if err != nil {
		t.Fatal(err)
	}
	if pointAt(t, f.Proposed, back).Need != 1 || pointAt(t, f.Proposed, move.Expiry()).Need != 2 {
		t.Fatal("postponement must reduce the source and expire at the destination")
	}
	assertPreheated(t, f.Proposed, move.To, 3)
}

func TestPhase3ManualAndFullCharge(t *testing.T) {
	d, db, dec := phase3Fixture(t)
	start := dec.At
	end := start.Add(d.Config.Schedule.ManualOverride)
	if err := db.AddOverride(t.Context(), start, end, policy.ReasonManual); err != nil {
		t.Fatal(err)
	}
	weekly := end.Add(time.Hour)
	d.Config.Schedule.WeeklyFullCharge = config.WeeklyCharge{
		Weekday: weekly.Weekday(), Start: config.Clock{Hour: weekly.Hour(), Minute: weekly.Minute()}, MaxDuration: 8 * time.Hour,
	}
	f, err := Forecast24(t.Context(), d, start, dec, store.Estimate{}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	manualEnd := pointAt(t, f.Current, end)
	if end.Sub(start) != 2*time.Hour || manualEnd.On || manualEnd.TankC >= d.Config.Tank.CutoffC-1 {
		t.Fatal("a timed manual request must be able to expire below cutoff")
	}
	for _, p := range f.Current.Points {
		if p.At.Before(end) && (!p.On || p.Reason != policy.ReasonManual) {
			t.Fatal("manual request lost priority")
		}
	}
	if p := pointAt(t, f.Current, weekly); !p.On || p.Reason != policy.ReasonWeeklyCharge {
		t.Fatal("missing weekly charge")
	}
	for _, p := range f.Current.Points {
		if p.At.After(weekly) && !p.On {
			if p.TankC < d.Config.Tank.CutoffC-1 || !p.At.Before(weekly.Add(d.Config.Schedule.WeeklyFullCharge.MaxDuration)) {
				t.Fatal("weekly charge should stop at the simulated cutoff")
			}
			t.Logf("manual expiry %.1f C, weekly stop %.1f C", manualEnd.TankC, p.TankC)
			return
		}
	}
	t.Fatal("weekly charge never ended")
}

func phase3Fixture(t *testing.T) (Deps, *store.Store, *Decision) {
	t.Helper()
	db := openStore(t)
	d := deps(db, nil)
	d.Config.Schedule.Day = config.DayWindow{}
	d.Config.Schedule.Night = config.Window{}
	d.Config.Schedule.WeeklyFullCharge = config.WeeklyCharge{}
	c, inlet := 53.0, 15.0
	return d, db, &Decision{At: drawTime, TankC: &c, InletC: &inlet}
}

func pointAt(t *testing.T, run *Scenario, at time.Time) ForecastPoint {
	t.Helper()
	for _, p := range run.Points {
		if p.At.Equal(at) {
			return p
		}
	}
	t.Fatalf("no forecast point at %v", at)
	return ForecastPoint{}
}

func assertPreheated(t *testing.T, run *Scenario, at time.Time, want int) {
	t.Helper()
	p := pointAt(t, run, at)
	if p.Need != want || p.Showers == nil || *p.Showers < float64(want) {
		t.Fatalf("reservation not ready: %+v", p)
	}
	for i := len(run.Points) - 1; i >= 0; i-- {
		x := run.Points[i]
		if x.At.Before(at) && x.On && x.Need < want && x.Reason == policy.ReasonBelowRequired {
			return
		}
	}
	t.Fatal("missing preheat before target")
}

func TestPhase3FullRequest(t *testing.T) {
	// Evaluate a hypothetical request against synthetic samples only.
	// Use different deadlines without changing either service override.
	start := drawTime
	cfg := testConfig()
	limit := start.Add(cfg.Schedule.WeeklyFullCharge.MaxDuration)
	trace := synth.Default(start, limit)
	trace.StartC = 53
	samples := sampleTrace(trace.Samples())
	cut := firstFull(t, samples, start, limit)
	short := start.Add(cfg.Schedule.ManualOverride)
	if !cut.After(short) || !cut.Before(limit) {
		t.Fatal("expected a full charge after the manual override would have expired")
	}
	if !firstFull(t, samples, start, short).IsZero() {
		t.Fatal("late cutoff confirmed a request that had already expired")
	}
	i := samples.index(cut)
	missing := append(slices.Clone(samples[:i-5]), samples[i:]...)
	off := slices.Clone(samples[:i+1])
	off[i].On = false
	for _, input := range []sampleTrace{missing, off, samples[:i]} {
		if !firstFull(t, input, start, limit).IsZero() {
			t.Fatal("unobserved cutoff counted as a complete charge")
		}
	}
	t.Logf("first uninterrupted cutoff after %v", cut.Sub(start))
}

// Inspect only the first cycle. Losing the end of that cycle leaves this
// trial unconfirmed, even if an unrelated later cycle reaches cutoff.
func firstFull(t *testing.T, samples sampleTrace, start, deadline time.Time) time.Time {
	t.Helper()
	a, err := analyze(t.Context(), samples, testConfig(), start, deadline)
	if err != nil {
		t.Fatal(err)
	}
	if len(a.cycles) == 0 {
		return time.Time{}
	}
	c := a.cycles[0]
	if !c.EndedByCutoff || c.HasGap || c.GapBefore {
		return time.Time{}
	}
	return c.End
}
