// ABOUTME: Tests forward projections against the existing reservation simulation.
// ABOUTME: Uses synthetic estimates, including uncertain and off-grid situations.

package engine

import (
	"testing"
	"time"

	"github.com/maroffo/acquacalda/internal/schedule"
	"github.com/maroffo/acquacalda/internal/store"
)

func TestForecast24(t *testing.T) {
	r := newLiveReplay(t, liveTrace(600), 0.85)
	now := drawTime
	c, inlet := 65.0, 15.0
	dec := &Decision{At: now, TankC: &c, InletC: &inlet}
	saved := store.Estimate{At: now, TankC: c}
	at := now.Add(2 * time.Hour)
	x := schedule.Extra{Created: now, Start: at, End: at.Add(2 * time.Hour), Target: 3, Count: 1}
	f, err := Forecast24(t.Context(), r.deps, now, dec, saved, &x, nil)
	if err != nil || f.Current == nil || f.Proposed == nil || f.Issue != "" || !f.From.Equal(now) || f.To.Sub(now) != 24*time.Hour {
		t.Fatalf("missing forecast: %+v %v", f, err)
	}
	for _, run := range []*Scenario{f.Current, f.Proposed} {
		points := run.Points
		if len(points) < 289 || !points[0].At.Equal(now) || !points[len(points)-1].At.Equal(f.To) || points[0].TankC != c || points[0].EUR != 0 {
			t.Fatal("wrong horizon or initial state")
		}
		if run.EUR != run.KWh*r.deps.Config.TariffEURPerKWh || run.EUR != points[len(points)-1].EUR {
			t.Fatal("inconsistent totals")
		}
		for i, point := range points[1:] {
			dt := point.At.Sub(points[i].At)
			if dt <= 0 || dt > PolicyStep || point.EUR < points[i].EUR || point.Showers == nil || point.Reason == "" {
				t.Fatal("missing or inconsistent samples")
			}
		}
	}
	found := map[time.Time]int{}
	for _, point := range f.Proposed.Points {
		found[point.At] = point.Need
	}
	if found[at] != 3 || found[x.End] != 2 || f.Current.Points[0].Need != 2 {
		t.Fatal("missing exact reservation edges")
	}
	p := Params(r.deps.Config, r.deps.Location)
	in := schedule.Inputs{Extras: []schedule.Extra{x}}
	want := forecast(p, saved, inlet, in, nil, schedule.Extra{End: f.To, Start: now, Target: 3})
	if f.Proposed.KWh != want.wh/1000 || want.wh == 0 {
		t.Fatal("energy differs from the preview simulator")
	}
}

func TestForecastIssues(t *testing.T) {
	r := newLiveReplay(t, liveTrace(600), 0.85)
	now := drawTime
	c, inlet := 80.0, 15.0
	for _, tc := range []struct {
		dec   *Decision
		issue string
	}{
		{nil, "stale"},
		{&Decision{At: now, Stale: true, TankC: &c, InletC: &inlet}, "stale"},
		{&Decision{At: now.Add(-3 * PolicyStep), TankC: &c, InletC: &inlet}, "stale"},
		{&Decision{At: now, Uncertain: true, TankC: &c, InletC: &inlet}, "uncertain"},
	} {
		f, err := Forecast24(t.Context(), r.deps, now, tc.dec, store.Estimate{}, nil, nil)
		if err != nil || f.Issue != tc.issue || f.Current != nil || f.Proposed != nil {
			t.Fatal("unreliable starting point projected")
		}
	}
}

func TestForecastKeepsRegularDecisions(t *testing.T) {
	r := newLiveReplay(t, liveTrace(600), 0.85)
	now := drawTime
	c, inlet := 75.0, 15.0
	dec := &Decision{At: now, TankC: &c, InletC: &inlet}
	x := schedule.Change{Created: now, Start: now, End: now.Add(17 * time.Second)}
	f, err := Forecast24(t.Context(), r.deps, now, dec, store.Estimate{}, nil, &x)
	if err != nil {
		t.Fatal(err)
	}
	if len(f.Proposed.Points) != len(f.Current.Points)+1 || !f.Proposed.Points[1].At.Equal(x.End) {
		t.Fatal("missing decision at the exact end of the change")
	}
	for i, baseline := range f.Current.Points[1:] {
		if !f.Proposed.Points[i+2].At.Equal(baseline.At) {
			t.Fatal("an edit moved later periodic checks")
		}
	}
}

func TestForecastReplacesOnlyProposedExtra(t *testing.T) {
	r := newLiveReplay(t, liveTrace(600), 0.85)
	db := openStore(t)
	r.deps.Store = db
	now := drawTime
	c, inlet := 75.0, 15.0
	dec := &Decision{At: now, TankC: &c, InletC: &inlet}
	before := schedule.Extra{Created: now, Start: now, End: now.Add(2 * time.Hour), Count: 1, Target: 3}
	if err := db.SetExtra(t.Context(), before); err != nil {
		t.Fatal(err)
	}
	after := before
	after.Start, after.End = before.End, before.End.Add(2*time.Hour)
	f, err := Forecast24(t.Context(), r.deps, now, dec, store.Estimate{}, &after, nil)
	if err != nil {
		t.Fatal(err)
	}
	if f.Current.Points[0].Need != 3 || f.Proposed.Points[0].Need != 2 {
		t.Fatal("the current extra must be replaced only in the proposal")
	}
	got, err := db.Extras(t.Context(), now, f.To)
	if err != nil || len(got) != 1 || !got[0].Start.Equal(now) {
		t.Fatal("comparison changed the stored reservation")
	}
}
