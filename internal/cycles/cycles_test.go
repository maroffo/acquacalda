// ABOUTME: Tests for heating-cycle detection from plug samples and for inferring water draws from cutoff-ended cycles
// ABOUTME: Covers energy integration with capped intervals, cutoff vs plug-off endings, data gaps and chain breaks

package cycles

import (
	"math"
	"slices"
	"testing"
	"time"

	"github.com/maroffo/acquacalda/internal/schedule"
)

const (
	threshold = 100.0
	maxGap    = 90 * time.Second
	every     = 30 * time.Second
)

var t0 = time.Date(2026, 12, 18, 7, 0, 0, 0, time.UTC)

// seg is a run of n samples every 30 s; skip is extra time left empty before the run.
type seg struct {
	n    int
	on   bool
	w    float64
	skip time.Duration
}

func build(segs ...seg) []Sample {
	var out []Sample
	at := t0
	for _, s := range segs {
		at = at.Add(s.skip)
		for range s.n {
			out = append(out, Sample{At: at, On: s.on, PowerW: s.w})
			at = at.Add(every)
		}
	}
	return out
}

func idle(n int) seg                   { return seg{n: n, on: true, w: 2} }
func heat(n int) seg                   { return seg{n: n, on: true, w: 1230} }
func plugOff(n int) seg                { return seg{n: n, on: false, w: 0} }
func after(d time.Duration, s seg) seg { s.skip = d; return s }
func mins(n int) time.Duration         { return time.Duration(n) * time.Minute }
func at(d time.Duration) time.Time     { return t0.Add(d) }

func TestDetect(t *testing.T) {
	// 50 samples at 1230 W every 30 s is 25 minutes: 512.5 Wh, the reference SQL gave 0.514 kWh
	// for a 25-minute cycle at about 1230 W.
	const wh25min = 50 * 1230 * 30.0 / 3600
	tests := []struct {
		name    string
		samples []Sample
		want    []Cycle
	}{
		{"single cycle ended by cutoff", build(idle(10), heat(50), idle(10)), []Cycle{
			{Start: at(mins(5)), End: at(mins(30)), EnergyWh: wh25min, EndedByCutoff: true},
		}},
		{"two cycles with the pause between them", build(idle(2), heat(4), idle(20), heat(6), idle(2)), []Cycle{
			{Start: at(mins(1)), End: at(mins(3)), EnergyWh: 4 * 1230 * 30.0 / 3600, EndedByCutoff: true},
			{Start: at(mins(13)), End: at(mins(16)), EnergyWh: 6 * 1230 * 30.0 / 3600, EndedByCutoff: true, PauseBefore: mins(10)},
		}},
		{"plug switched off ends the cycle without a cutoff", build(idle(2), heat(4), plugOff(4)), []Cycle{
			{Start: at(mins(1)), End: at(mins(3)), EnergyWh: 4 * 1230 * 30.0 / 3600},
		}},
		{"power at the threshold is not heating", build(idle(2), seg{n: 3, on: true, w: 100}, heat(2), idle(2)), []Cycle{
			{Start: at(mins(5) / 2), End: at(mins(7) / 2), EnergyWh: 2 * 1230 * 30.0 / 3600, EndedByCutoff: true},
		}},
		{"gap inside the cycle is capped and flagged", build(idle(2), heat(4), after(mins(5), heat(4)), idle(2)), []Cycle{
			// the sample before the hole counts for 90 s instead of 5.5 minutes
			{Start: at(mins(1)), End: at(mins(10)), EnergyWh: (7*30 + 90) * 1230 / 3600.0, EndedByCutoff: true, HasGap: true},
		}},
		{"gap at the end boundary is not a cutoff", build(idle(2), heat(4), after(mins(5), idle(2))), []Cycle{
			{Start: at(mins(1)), End: at(mins(8)), EnergyWh: (3*30 + 90) * 1230 / 3600.0, HasGap: true},
		}},
		{"gap while idle before a cycle", build(idle(2), heat(2), idle(2), after(mins(30), idle(2)), heat(2), idle(2)), []Cycle{
			{Start: at(mins(1)), End: at(mins(2)), EnergyWh: 2 * 1230 * 30.0 / 3600, EndedByCutoff: true},
			{Start: at(mins(34)), End: at(mins(35)), EnergyWh: 2 * 1230 * 30.0 / 3600, EndedByCutoff: true, GapBefore: true, PauseBefore: mins(32)},
		}},
		{"cycle still running at the end of the data is not reported", build(idle(2), heat(4)), nil},
		{"cycle at the start of the data", build(heat(4), idle(2)), []Cycle{
			{Start: at(0), End: at(mins(2)), EnergyWh: 4 * 1230 * 30.0 / 3600, EndedByCutoff: true},
		}},
		{"no samples", nil, nil},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := Detect(tc.samples, threshold, maxGap)
			assertCycles(t, got, tc.want)
		})
	}
}

func TestDetectSortsItsInput(t *testing.T) {
	samples := build(idle(2), heat(4), idle(20), heat(6), idle(2))
	want := Detect(samples, threshold, maxGap)
	shuffled := slices.Clone(samples)
	slices.Reverse(shuffled)
	assertCycles(t, Detect(shuffled, threshold, maxGap), want)
	if !slices.IsSortedFunc(shuffled, func(a, b Sample) int { return b.At.Compare(a.At) }) {
		t.Error("Detect modified the caller's slice")
	}
}

func assertCycles(t *testing.T, got, want []Cycle) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("got %d cycles %+v, want %d %+v", len(got), got, len(want), want)
	}
	for i := range want {
		g, w := got[i], want[i]
		if !g.Start.Equal(w.Start) || !g.End.Equal(w.End) || g.EndedByCutoff != w.EndedByCutoff ||
			g.HasGap != w.HasGap || g.GapBefore != w.GapBefore || g.PauseBefore != w.PauseBefore ||
			math.Abs(g.EnergyWh-w.EnergyWh) > 1e-9 {
			t.Errorf("cycle %d = %+v, want %+v", i, g, w)
		}
	}
}

func TestInferDraws(t *testing.T) {
	const lossW, minDraw = 60.0, 100.0
	const lead = 2 * time.Minute
	h := func(hours float64) time.Time { return t0.Add(time.Duration(hours * float64(time.Hour))) }
	ok := func(start, end time.Time, wh float64) Cycle {
		return Cycle{Start: start, End: end, EnergyWh: wh, EndedByCutoff: true}
	}
	tests := []struct {
		name      string
		cycles    []Cycle
		wantDraws []Draw
		wantGaps  []schedule.Interval
	}{
		{"first cycle alone gives nothing", []Cycle{ok(h(0), h(1), 900)}, nil, nil},
		{"draw is energy minus losses since the last cutoff", []Cycle{ok(h(0), h(1), 900), ok(h(3), h(3.5), 600)},
			[]Draw{{At: h(3).Add(-lead), EnergyWh: 600 - 60*2.5, Cycle: 1}}, nil},
		{"loss-only cycle is below the minimum draw", []Cycle{ok(h(0), h(1), 900), ok(h(3), h(3.5), 160)}, nil, nil},
		{"negative balance gives nothing", []Cycle{ok(h(0), h(1), 900), ok(h(3), h(3.5), 50)}, nil, nil},
		{"minimum draw is inclusive", []Cycle{ok(h(0), h(1), 900), ok(h(3), h(3.5), 250)},
			[]Draw{{At: h(3).Add(-lead), EnergyWh: 100, Cycle: 1}}, nil},
		{"each draw counts losses from the previous cutoff", []Cycle{ok(h(0), h(1), 900), ok(h(3), h(3.5), 600), ok(h(5), h(5.5), 1000)},
			[]Draw{{At: h(3).Add(-lead), EnergyWh: 450, Cycle: 1}, {At: h(5).Add(-lead), EnergyWh: 880, Cycle: 2}}, nil},
		{"plug-off cycle breaks the chain until the next cutoff", []Cycle{
			ok(h(0), h(1), 900),
			{Start: h(2), End: h(2.5), EnergyWh: 400},
			ok(h(4), h(4.5), 800),
			ok(h(6), h(6.5), 700),
		}, []Draw{{At: h(6).Add(-lead), EnergyWh: 700 - 60*2, Cycle: 3}}, []schedule.Interval{{Start: h(1), End: h(4.5)}}},
		{"cycle with a data gap gives no draw but its cutoff restarts the chain", []Cycle{
			ok(h(0), h(1), 900),
			{Start: h(2), End: h(2.5), EnergyWh: 400, EndedByCutoff: true, HasGap: true},
			ok(h(4), h(4.5), 800),
		}, []Draw{{At: h(4).Add(-lead), EnergyWh: 800 - 60*2, Cycle: 2}}, []schedule.Interval{{Start: h(1), End: h(2.5)}}},
		{"data gap before a cycle breaks the chain", []Cycle{
			ok(h(0), h(1), 900),
			{Start: h(4), End: h(4.5), EnergyWh: 800, EndedByCutoff: true, GapBefore: true},
			ok(h(6), h(6.5), 700),
		}, []Draw{{At: h(6).Add(-lead), EnergyWh: 580, Cycle: 2}}, []schedule.Interval{{Start: h(1), End: h(4.5)}}},
		{"consecutive unreliable cycles make one gap", []Cycle{
			ok(h(0), h(1), 900),
			{Start: h(2), End: h(2.5), EnergyWh: 400},
			{Start: h(3), End: h(3.5), EnergyWh: 400},
			ok(h(4), h(4.5), 800),
		}, nil, []schedule.Interval{{Start: h(1), End: h(4.5)}}},
		{"cycles before the first cutoff are ignored", []Cycle{
			{Start: h(0), End: h(1), EnergyWh: 400},
			ok(h(2), h(2.5), 800),
			ok(h(4), h(4.5), 700),
		}, []Draw{{At: h(4).Add(-lead), EnergyWh: 580, Cycle: 2}}, nil},
		{"first cutoff anchors the chain even with a data gap", []Cycle{
			{Start: h(0), End: h(1), EnergyWh: 900, EndedByCutoff: true, HasGap: true, GapBefore: true},
			ok(h(3), h(3.5), 600),
		}, []Draw{{At: h(3).Add(-lead), EnergyWh: 450, Cycle: 1}}, nil},
		{"trailing unreliable cycle leaves a gap to its end", []Cycle{
			ok(h(0), h(1), 900),
			{Start: h(2), End: h(2.5), EnergyWh: 400},
		}, nil, []schedule.Interval{{Start: h(1), End: h(2.5)}}},
		{"no cycles", nil, nil, nil},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			draws, gaps := InferDraws(tc.cycles, lossW, minDraw, lead)
			if len(draws) != len(tc.wantDraws) {
				t.Fatalf("draws = %+v, want %+v", draws, tc.wantDraws)
			}
			for i, w := range tc.wantDraws {
				if !draws[i].At.Equal(w.At) || math.Abs(draws[i].EnergyWh-w.EnergyWh) > 1e-9 || draws[i].Cycle != w.Cycle {
					t.Errorf("draw %d = %+v, want %+v", i, draws[i], w)
				}
			}
			if len(gaps) != len(tc.wantGaps) {
				t.Fatalf("gaps = %+v, want %+v", gaps, tc.wantGaps)
			}
			for i, w := range tc.wantGaps {
				if !gaps[i].Start.Equal(w.Start) || !gaps[i].End.Equal(w.End) {
					t.Errorf("gap %d = %+v, want %+v", i, gaps[i], w)
				}
			}
		})
	}
}

// TestMeasuredCycles (review R4) pins Detect and InferDraws on a fixture shaped like the cycles
// measured with the plug always on (quality_reports/research: duration, energy and pause before
// each cycle; relative times only). Every pause and duration is a whole number of minutes, so at
// 60 W the losses since the previous cutoff are one Wh per minute and the draws are easy to check
// by hand. The five cycles the research labels as standing losses yield no draw; the second
// cycle, the end of the initial filling, reads as a small draw.
func TestMeasuredCycles(t *testing.T) {
	measured := []struct {
		pauseMin, durMin int
		kwh              float64
	}{
		{0, 222, 4.56}, {67, 13, 0.25}, {98, 115, 2.36}, {284, 11, 0.23}, {233, 13, 0.26}, {28, 25, 0.51},
		{96, 24, 0.49}, {162, 9, 0.18}, {107, 27, 0.56}, {151, 9, 0.19}, {146, 10, 0.20}, {4, 52, 1.09},
	}
	const every = 30 * time.Second
	var samples []Sample
	var starts []time.Time
	at := t0
	for _, m := range measured {
		for end := at.Add(time.Duration(m.pauseMin) * time.Minute); at.Before(end); at = at.Add(every) {
			samples = append(samples, Sample{At: at, On: true})
		}
		starts = append(starts, at)
		power := m.kwh * 1000 / (float64(m.durMin) / 60)
		for end := at.Add(time.Duration(m.durMin) * time.Minute); at.Before(end); at = at.Add(every) {
			samples = append(samples, Sample{At: at, On: true, PowerW: power})
		}
	}
	for range 10 { // an idle tail: the thermostat cut the last cycle
		samples = append(samples, Sample{At: at, On: true})
		at = at.Add(every)
	}

	cs := Detect(samples, 100, 90*time.Second)
	if len(cs) != len(measured) {
		t.Fatalf("Detect found %d cycles, want %d", len(cs), len(measured))
	}
	for i, m := range measured {
		c := cs[i]
		pause := time.Duration(m.pauseMin) * time.Minute
		if !c.Start.Equal(starts[i]) || c.End.Sub(c.Start) != time.Duration(m.durMin)*time.Minute ||
			math.Abs(c.EnergyWh-m.kwh*1000) > 1e-6 || c.PauseBefore != pause ||
			!c.EndedByCutoff || c.HasGap || c.GapBefore {
			t.Errorf("cycle %d = %+v, want %d min, %.2f kWh, pause %v, clean and ended by the cutoff", i+1, c, m.durMin, m.kwh, pause)
		}
	}

	draws, gaps := InferDraws(cs, 60, 100, 2*time.Minute)
	// Energy minus one Wh per minute since the previous cutoff (its pause plus its duration):
	// cycle 2: 250 - 80; 3: 2360 - 213; 6: 510 - 53; 7: 490 - 120; 9: 560 - 134; 12: 1090 - 56.
	// Cycles 4, 5, 8, 10 and 11 give -65, 14, 9, 30 and 44 Wh: below the 100 Wh minimum.
	want := map[int]float64{1: 170, 2: 2147, 5: 457, 6: 370, 8: 426, 11: 1034}
	if len(draws) != len(want) || len(gaps) != 0 {
		t.Fatalf("draws %+v, gaps %+v; want %d draws and no gaps", draws, gaps, len(want))
	}
	for _, d := range draws {
		w, ok := want[d.Cycle]
		if !ok || math.Abs(d.EnergyWh-w) > 1e-6 || !d.At.Equal(starts[d.Cycle].Add(-2*time.Minute)) {
			t.Errorf("draw %+v, want %.0f Wh two minutes before cycle %d", d, w, d.Cycle+1)
		}
	}
}
