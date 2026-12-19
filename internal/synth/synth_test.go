// ABOUTME: Tests for the synthetic always-on plug samples: loss cycles, draw cycles, holes, energy balance and exact metering
// ABOUTME: Runs the generated samples through cycles.Detect, the same path the engine uses

package synth

import (
	"math"
	"testing"
	"time"

	"github.com/maroffo/acquacalda/internal/cycles"
	"github.com/maroffo/acquacalda/internal/schedule"
)

var t0 = time.Date(2030, 1, 7, 0, 0, 0, 0, time.UTC)

func detect(s Scenario) []cycles.Cycle {
	samples := s.Samples()
	in := make([]cycles.Sample, len(samples))
	for i, x := range samples {
		in[i] = cycles.Sample{At: x.At, On: x.On, PowerW: x.PowerW}
	}
	return cycles.Detect(in, 100, 90*time.Second)
}

func TestLossCyclesOnly(t *testing.T) {
	s := Default(t0, t0.Add(24*time.Hour))
	samples := s.Samples()
	if want := 24 * 60 * 2; len(samples) != want {
		t.Fatalf("got %d samples, want %d (every 30 s for a day)", len(samples), want)
	}
	for _, x := range samples {
		if !x.On {
			t.Fatalf("sample at %v is off, want the plug always on", x.At)
		}
	}
	cs := detect(s)
	// 3 K of hysteresis at 60 W of losses: a restart about every 4.7 hours.
	if len(cs) < 4 || len(cs) > 6 {
		t.Fatalf("got %d cycles in a day, want about 5", len(cs))
	}
	for _, c := range cs {
		if !c.EndedByCutoff || c.HasGap || c.GapBefore {
			t.Errorf("cycle %+v, want a clean cutoff-ended cycle", c)
		}
		if c.EnergyWh < 250 || c.EnergyWh > 330 {
			t.Errorf("cycle at %v has %.0f Wh, want about 3 K of the tank (about 280 Wh)", c.Start, c.EnergyWh)
		}
	}
}

func TestDrawMakesALongCycle(t *testing.T) {
	s := Default(t0, t0.Add(12*time.Hour))
	s.Draws = []cycles.Draw{{At: t0.Add(2 * time.Hour), EnergyWh: 2500}}
	cs := detect(s)
	var long *cycles.Cycle
	for i := range cs {
		if cs[i].EnergyWh > 2000 {
			long = &cs[i]
		}
	}
	if long == nil {
		t.Fatalf("no cycle above 2 kWh in %+v", cs)
	}
	if d := long.Start.Sub(t0.Add(2 * time.Hour)); d < 0 || d > time.Minute {
		t.Errorf("long cycle starts %v after the draw, want within a minute", d)
	}
	if math.Abs(long.EnergyWh-2500) > 400 {
		t.Errorf("long cycle has %.0f Wh, want the draw (2500 Wh) plus some losses", long.EnergyWh)
	}
}

func TestHoleSkipsSamples(t *testing.T) {
	s := Default(t0, t0.Add(2*time.Hour))
	hole := schedule.Interval{Start: t0.Add(30 * time.Minute), End: t0.Add(45 * time.Minute)}
	s.Holes = []schedule.Interval{hole}
	for _, x := range s.Samples() {
		if hole.Contains(x.At) {
			t.Fatalf("sample at %v inside the hole", x.At)
		}
	}
}

// TestMeteredEnergyIsTheHeatDelivered: a lossless tank that loses a draw and heats back to the
// cutoff meters exactly the drawn heat, including the interval in which the thermostat cuts.
func TestMeteredEnergyIsTheHeatDelivered(t *testing.T) {
	s := Default(t0, t0.Add(6*time.Hour))
	s.Tank.LossWAtCutoff = 0
	s.Draws = []cycles.Draw{{At: t0.Add(time.Hour), EnergyWh: 1000}}
	var metered float64
	partial := 0
	for _, x := range s.Samples() {
		metered += x.PowerW * s.Every.Hours()
		if x.PowerW > 0 && x.PowerW < s.Tank.HeaterW {
			partial++
		}
	}
	if math.Abs(metered-1000) > 1e-6 || partial != 1 {
		t.Errorf("metered %.6f Wh with %d partial samples, want the 1000 Wh drawn and one cutoff sample", metered, partial)
	}
}
