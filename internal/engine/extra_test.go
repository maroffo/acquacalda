// ABOUTME: Exercises extra shower previews against a synthetic running tank.
// ABOUTME: Covers immediate, delayed, unsupported and uncertain requests.

package engine

import (
	"testing"
	"time"

	"github.com/maroffo/acquacalda/internal/schedule"
	"github.com/maroffo/acquacalda/internal/store"
)

func TestExtraForecast(t *testing.T) {
	r := newLiveReplay(t, liveTrace(600), 0.85)
	_, saved := r.current(drawTime, store.Estimate{})
	temp, inlet := 65.0, 15.0
	dec := &Decision{At: drawTime, TankC: &temp, InletC: &inlet}
	forecast := func(count int, at time.Time) ExtraPlan {
		t.Helper()
		x, err := PlanExtra(t.Context(), r.deps, drawTime, at, count, dec, saved)
		if err != nil {
			t.Fatal(err)
		}
		return x
	}
	x := forecast(1, drawTime)
	if x.Target != 3 || x.Issue != "" || x.ReadyAt == nil || !x.ReadyAt.After(drawTime) || x.HeatingMinutes < 30 || x.ExtraEUR <= 0 || x.End.Sub(x.Start) != 2*time.Hour {
		t.Fatalf("immediate: %+v", x)
	}
	at := drawTime.Add(3 * time.Hour)
	if x = forecast(1, at); x.ReadyAt == nil || !x.ReadyAt.Equal(at) || x.HeatingMinutes < 30 {
		t.Fatalf("preheat: %+v", x)
	}
	temp = 88
	if x = forecast(1, drawTime); x.ReadyAt == nil || !x.ReadyAt.Equal(drawTime) || x.ExtraEUR != 0 || x.HeatingMinutes != 0 {
		t.Fatalf("already ready: %+v", x)
	}
	if x = forecast(2, drawTime); x.Issue != "capacity" || x.ReadyAt != nil {
		t.Fatalf("impossible: %+v", x)
	}
	temp = 42
	if x = forecast(1, drawTime); x.Issue != "timeout" || x.ReadyAt != nil {
		t.Fatalf("late: %+v", x)
	}
	dec.Uncertain = true
	if x = forecast(1, drawTime); x.Issue != "uncertain" || x.ReadyAt != nil {
		t.Fatal("unconfirmed availability")
	}
	dec.Stale = true
	if x = forecast(1, drawTime); x.Issue != "stale" || x.ReadyAt != nil {
		t.Fatal("stale availability")
	}
}

func TestCurrentSchedulesExtraBoundaries(t *testing.T) {
	samples := liveTrace(600)
	r := newLiveReplay(t, samples, 0.85)
	db := openStore(t)
	insert(t, db, samples)
	r.deps.Store = db
	now := drawTime.Add(-30 * time.Minute)
	x := schedule.Extra{Created: now, Start: now.Add(7 * time.Minute), End: now.Add(127 * time.Minute), Count: 1, Target: 3}
	if err := db.SetExtra(t.Context(), x); err != nil {
		t.Fatal(err)
	}
	before, state := r.current(now, store.Estimate{})
	if !before.ExtraBoundary.Equal(x.Start) || before.Need != 2 {
		t.Fatal("missing scheduled start")
	}
	active, state := r.current(x.Start, state)
	if !active.ExtraBoundary.Equal(x.End) || active.Need != 3 {
		t.Fatal("missing expiry")
	}
	after, _ := r.current(x.End, state)
	if !after.ExtraBoundary.IsZero() || after.Need != 2 {
		t.Fatal("extra not expired")
	}
}

func TestExtraForecastAfterPostponement(t *testing.T) {
	samples := liveTrace(600)
	r := newLiveReplay(t, samples, 0.85)
	db := openStore(t)
	r.deps.Store = db
	now := drawTime
	c := schedule.Change{Created: now, Start: now, End: now.Add(time.Hour), To: now.Add(2 * time.Hour)}
	if _, err := db.AddChange(t.Context(), c); err != nil {
		t.Fatal(err)
	}
	temp, inlet := 80.0, 15.0
	d := &Decision{At: now, TankC: &temp, InletC: &inlet}
	plan, err := PlanExtra(t.Context(), r.deps, now, now, 1, d, store.Estimate{})
	if err != nil || plan.Total != 2 || plan.Issue != "" {
		t.Fatalf("reduced window: %+v %v", plan, err)
	}
	plan, err = PlanExtra(t.Context(), r.deps, now, c.To, 1, d, store.Estimate{})
	if err != nil || plan.Total != 4 || plan.Issue != "capacity" {
		t.Fatalf("combined target: %+v %v", plan, err)
	}
}
