// ABOUTME: Exercises the running shadow against synthetic meter readings and completed reports.
// ABOUTME: Covers delayed draw recognition, restart, stale input and uncertainty during outages.

package engine

import (
	"math"
	"slices"
	"testing"
	"time"

	"github.com/maroffo/acquacalda/internal/store"
)

func (r *liveReplay) current(at time.Time, prior store.Estimate) (*Decision, store.Estimate) {
	r.t.Helper()
	dec, state, err := Current(r.t.Context(), r.deps, monday, at, prior, 5*time.Minute)
	if err != nil || dec == nil {
		r.t.Fatalf("current: %v, %v", dec, err)
	}
	return dec, state
}

func TestCurrentReconcilesOnlyOnce(t *testing.T) {
	r := newLiveReplay(t, liveTrace(3200), 0.85)
	at := drawTime.Add(20 * time.Minute)
	initial, prev := r.current(drawTime, store.Estimate{})
	if initial.On || initial.Uncertain {
		t.Fatal("expected a settled anchor")
	}
	pending, prev := r.current(at, prev)
	if !pending.Uncertain || pending.Uncertainty != "heating" || pending.Stale || pending.On {
		t.Fatalf("open: %+v", pending)
	}
	cutoff := r.full.Cycles[1].End
	dec, prev := r.current(cutoff, prev)
	if dec.Uncertain || !dec.On || *dec.Showers >= 2 || *r.at(cutoff).Decision.Showers < 2 {
		t.Fatalf("confirmed draw must leave a shortage despite retrospective heating: %+v", dec)
	}
	same, prev := r.current(cutoff, prev)
	if *same.TankC != *dec.TankC {
		t.Fatal("double debit on reevaluation")
	}
	next, prev := r.current(cutoff.Add(5*time.Minute), prev)
	if *next.TankC <= *dec.TankC || *next.Showers >= 2 {
		t.Fatal("expected only five minutes of issued heat")
	}
	for i := 2; i <= 10; i++ {
		next, prev = r.current(cutoff.Add(time.Duration(i)*5*time.Minute), prev)
	}
	if *next.Showers < 2 || next.Uncertain {
		t.Fatal("no recovery after issued heat")
	}
}

func TestCurrentOffAndMissing(t *testing.T) {
	for _, off := range []bool{false, true} {
		samples := liveTrace(600)
		start := drawTime.Add(-15 * time.Minute)
		i := samples.index(start)
		if off {
			samples[i].On = false
		} else {
			samples = slices.Delete(samples, i, i+6)
		}
		r := newLiveReplay(t, samples, 0.85)
		_, state := r.current(start.Add(-time.Minute), store.Estimate{})
		if off {
			dec, _ := r.current(start, state)
			if dec.Uncertainty != "off" || dec.Stale {
				t.Fatalf("unpowered: %+v", dec)
			}
		}
		dec, state := r.current(start.Add(8*time.Minute), state)
		if !dec.Uncertain || dec.Uncertainty != "gap" || dec.Stale {
			t.Fatalf("unresolved gap: %+v", dec)
		}
		after, _ := r.current(r.full.Cycles[1].End, state)
		if after.Uncertain {
			t.Fatal("new cutoff must close uncertainty")
		}
	}
}

func TestCurrentStaleAndExpiredHeat(t *testing.T) {
	samples := liveTrace(600)
	at := drawTime.Add(-10 * time.Minute)
	r := newLiveReplay(t, samples[:samples.index(at)+1], 0.85)
	_, state := r.current(at, store.Estimate{})
	state.TankC = 50
	state.On = true
	dec, unchanged := r.current(at.Add(20*time.Minute), state)
	if !dec.Stale || *dec.TankC >= 50 || unchanged != state {
		t.Fatal("stale reading must cool without advancing checkpoint")
	}
	fresh := newLiveReplay(t, samples, 0.85)
	d, _ := fresh.current(at.Add(10*time.Minute), state)
	maxRise := Params(r.deps.Config, time.UTC).Tank.HeatRateKPerHour() / 12
	if math.Abs(*d.TankC-50) > maxRise {
		t.Fatal("expired decision credited beyond one evaluation period")
	}
}

func TestCurrentSpansReportBoundary(t *testing.T) {
	r := newLiveReplay(t, liveTrace(3200), 0.85)
	_, state := r.current(drawTime, store.Estimate{})
	now := drawTime.Add(25 * time.Minute)
	dec, _, err := Current(t.Context(), r.deps, drawTime.Add(-time.Minute), now, state, 5*time.Minute)
	if err != nil || dec == nil || !dec.Uncertain {
		t.Fatalf("moving report boundary lost live checkpoint: %+v %v", dec, err)
	}
}

func TestCurrentClosedGap(t *testing.T) {
	samples := liveTrace(3200)
	i := samples.index(drawTime.Add(10 * time.Minute))
	r := newLiveReplay(t, slices.Delete(samples, i, i+8), 0.85)
	if len(r.full.Draws) != 1 || !r.full.Draws[0].FromGap {
		t.Fatal("expected a single aggregate draw")
	}
	_, state := r.current(drawTime, store.Estimate{})
	cutoff := r.full.Cycles[1].End
	dec, updated := r.current(cutoff, state)
	if dec.Uncertain || *dec.Showers >= 2 {
		t.Fatalf("missed aggregate draw: %+v", dec)
	}
	again, _ := r.current(cutoff, updated)
	if *dec.TankC != *again.TankC {
		t.Fatal("aggregate draw counted twice")
	}
}

func TestCurrentExpiryAtPollBoundary(t *testing.T) {
	samples := liveTrace(600)
	at := drawTime.Add(-10 * time.Minute)
	r := newLiveReplay(t, samples[:samples.index(at)+1], 0.85)
	_, state := r.current(at, store.Estimate{})
	boundary := at.Add(3 * r.deps.Config.Plug.PollInterval)
	if dec, _ := r.current(boundary, state); dec.Stale {
		t.Fatal("reading is still valid at exactly three poll intervals")
	}
	dec, next := r.current(boundary.Add(time.Millisecond), state)
	if !dec.Stale || next != state {
		t.Fatal("a late poll within the same second must mark the decision stale and preserve the checkpoint")
	}
}

func TestCurrentResumedSampleCannotRestoreExpiredHeat(t *testing.T) {
	samples := liveTrace(600)
	at := drawTime.Add(-10 * time.Minute)
	i := samples.index(at)
	r := newLiveReplay(t, slices.Delete(samples, i+1, i+2), 0.85)
	r.deps.Config.Plug.PollInterval = 10 * time.Second
	_, state := r.current(at, store.Estimate{})
	state.TankC, state.On = 50, true
	expired, checkpoint := r.current(at.Add(45*time.Second), state)
	if !expired.Stale || checkpoint != state {
		t.Fatal("expected expired reading")
	}
	resumed, _ := r.current(at.Add(time.Minute), checkpoint)
	if resumed.Stale || *resumed.TankC > *expired.TankC {
		t.Fatal("recovery credited heat during stale readings")
	}
}
