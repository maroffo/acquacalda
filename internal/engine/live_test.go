// ABOUTME: Compares decisions from sample prefixes with the completed dry-run replay.
// ABOUTME: Only synthetic inputs are used. No service, plug or private data is involved.

package engine

import (
	"context"
	"math"
	"slices"
	"testing"
	"time"

	"github.com/maroffo/acquacalda/internal/config"
	"github.com/maroffo/acquacalda/internal/cycles"
	"github.com/maroffo/acquacalda/internal/schedule"
	"github.com/maroffo/acquacalda/internal/store"
	"github.com/maroffo/acquacalda/internal/synth"
)

func TestLiveBeforeCutoff(t *testing.T) {
	small := liveTrace(600)
	large := liveTrace(3200)
	at := drawTime.Add(20 * time.Minute)
	i := large.index(at)
	if i == len(large) || small.index(at) != i || !slices.Equal(small[:i+1], large[:i+1]) || large[i].PowerW <= CycleThresholdW {
		t.Fatal("both draws must produce the same observations through the alert threshold")
	}
	less := newLiveReplay(t, small, 0.85)
	more := newLiveReplay(t, large, 0.85)
	before := more.at(at)
	if !before.EndStateApproximate || before.Decision.Stale || len(before.Draws) != 0 {
		t.Fatal("open cycle should have a fresh sample but no confirmed draw")
	}
	if *before.Decision.TankC != *less.at(at).Decision.TankC || *before.Decision.Showers < 2 {
		t.Fatal("the available readings do not distinguish these draws")
	}
	if less.full.Shadows[0].DeficitMinutes != 0 || more.full.Shadows[0].DeficitMinutes < 15 || len(more.full.Shadows[0].ColdShowers) != 0 {
		t.Fatal("only the large draw should leave the reserve short for at least 15 minutes")
	}
	if more.reserveAt(at) >= 2 || less.reserveAt(at) < 2 {
		t.Fatal("completed replays should disagree about readiness at the same instant")
	}
	if len(more.full.Cycles) < 2 {
		t.Fatal("missing second cutoff")
	}
	cutoff := more.full.Cycles[1].End
	lastHeating := more.at(cutoff.Add(-30 * time.Second))
	closed := more.at(cutoff)
	if len(lastHeating.Draws) != 0 || len(closed.Draws) != 1 || closed.EndStateApproximate || *closed.Decision.Showers < 2 {
		t.Fatal("the first confirmed draw arrives after recovery")
	}
	if more.at(cutoff.Add(5 * time.Minute)).Shadows[0].DeficitMinutes != more.full.Shadows[0].DeficitMinutes {
		t.Fatal("recovered episode lost after the cutoff")
	}
	// Removing the future in storage must give the same answer as the time filter.
	prefix := newLiveReplay(t, large[:i+1], 0.85)
	if math.Abs(*prefix.full.Decision.TankC-*before.Decision.TankC) > 1e-10 || len(prefix.full.Draws) != 0 {
		t.Fatal("future samples affected an earlier decision")
	}
}

// Evaluate with every sample, even more often than the service normally does.
// The five-minute replay timeline can miss short dips, so use the simulator's
// minute counter for the duration of this single synthetic episode.
func TestLiveAlertVisibility(t *testing.T) {
	for _, eta := range []float64{0.7, 0.85, 1.0} {
		for _, wh := range []float64{0, 600, 3200} {
			r := newLiveReplay(t, liveTrace(wh), eta)
			visible, pending := r.observe()
			deficit := r.full.Shadows[0].DeficitMinutes
			t.Logf("usable %.2f draw %.0f Wh: replay %d min, longest visible shortage %v, longest pending cycle %v", eta, wh, deficit, visible, pending)
			if visible != 0 {
				t.Errorf("unexpected visible shortage for eta %.2f, draw %.0f Wh", eta, wh)
			}
			if wh == 0 && (pending == 0 || len(r.full.Draws) != 0) {
				t.Error("expected a thermostat cycle with losses alone")
			}
			if wh > 0 && pending < 15*time.Minute {
				t.Error("expected an unfinished cycle longer than the alert delay")
			}
			switch {
			case wh < 3200 && deficit != 0:
				t.Error("unexpected shortage after losses or small draw")
			case wh == 3200 && eta < 1 && deficit < 15:
				t.Error("missing sustained shortage in hindsight")
			case wh == 3200 && eta == 1 && deficit >= 15:
				t.Error("full usable capacity should keep the dip below the alert delay")
			}
		}
	}
}

var drawTime = monday.Add(time.Hour)

func liveTrace(wh float64) sampleTrace {
	s := synth.Default(monday, monday.Add(6*time.Hour))
	// Begin below the thermostat restart temperature for an early anchor.
	s.StartC = s.Tank.CutoffC - s.RestartK
	if wh > 0 {
		s.Draws = []cycles.Draw{{At: drawTime, EnergyWh: wh}}
	}
	return s.Samples()
}

// Keep repeated prefix evaluations in memory. All non-metered inputs are constant.
type sampleTrace []store.Sample

func (s sampleTrace) index(at time.Time) int {
	i, _ := slices.BinarySearchFunc(s, at, func(x store.Sample, t time.Time) int { return x.At.Compare(t) })
	return i
}

func (s sampleTrace) Samples(_ context.Context, from, to time.Time) ([]store.Sample, error) {
	return s[s.index(from):s.index(to)], nil
}

func (sampleTrace) Events(context.Context, time.Time, time.Time) ([]store.Event, error) {
	return nil, nil
}

func (sampleTrace) Overrides(context.Context, time.Time, time.Time) ([]store.Override, error) {
	return nil, nil
}

func (sampleTrace) AtHomeIntervals(context.Context, time.Time, time.Time) ([]store.Interval, error) {
	return nil, nil
}

type liveReplay struct {
	t       *testing.T
	samples sampleTrace
	deps    Deps
	full    Result
}

func newLiveReplay(t *testing.T, samples sampleTrace, eta float64) *liveReplay {
	cfg := testConfig()
	cfg.Schedule.Night = config.Window{}
	cfg.Schedule.Day = config.DayWindow{}
	cfg.Termometri.FallbackInletC = 10
	cfg.Tank.UsableFraction = eta
	r := &liveReplay{t: t, samples: samples, deps: Deps{Config: cfg, Store: samples, Location: time.UTC}}
	r.full = r.at(samples[len(samples)-1].At)
	return r
}

func (r *liveReplay) at(now time.Time) Result {
	r.t.Helper()
	result, err := Evaluate(r.t.Context(), r.deps, monday, now.Add(time.Second), now, []float64{r.deps.Config.Tank.UsableFraction})
	if err != nil {
		r.t.Fatal(err)
	}
	if result.Decision == nil || result.Decision.Showers == nil || result.Decision.TankC == nil || len(result.Shadows) != 1 {
		r.t.Fatal("expected a single initialized shadow")
	}
	return result
}

// The replay timeline has one point every five minutes.
func (r *liveReplay) reserveAt(at time.Time) float64 {
	p := Params(r.deps.Config, r.deps.Location)
	for _, x := range slices.Backward(r.full.Timeline) {
		if !x.At.After(at) {
			return p.Tank.Showers(x.TankC, r.deps.Config.Termometri.FallbackInletC)
		}
	}
	r.t.Fatal("missing replay point")
	return 0
}

func (r *liveReplay) observe() (visible, pending time.Duration) {
	var short, open time.Duration
	for i, s := range r.samples {
		if !s.At.After(r.full.Start) || i+1 == len(r.samples) {
			continue
		}
		res := r.at(s.At)
		dt := r.samples[i+1].At.Sub(s.At)
		if res.EndStateApproximate {
			open += dt
			pending = max(pending, open)
		} else {
			open = 0
		}
		d := res.Decision
		if !d.Stale && *d.Showers < float64(d.Need) {
			short += dt
			visible = max(visible, short)
		} else {
			short = 0
		}
	}
	return visible, pending
}

func (sampleTrace) Extras(context.Context, time.Time, time.Time) ([]schedule.Extra, error) {
	return nil, nil
}

func (sampleTrace) Changes(context.Context, time.Time, time.Time) ([]schedule.Change, error) {
	return nil, nil
}
