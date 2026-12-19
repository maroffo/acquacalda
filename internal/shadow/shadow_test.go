// ABOUTME: Tests for the shadow tank simulation: cold showers with and without preheat, energy balance, cutoff tracking
// ABOUTME: Also checks deficit minutes, the 5-minute timeline, gap clipping, and benchmarks a week at 1-minute steps

package shadow

import (
	"math"
	"slices"
	"testing"
	"time"
	_ "time/tzdata" // the tests need Europe/Rome on any machine

	"github.com/maroffo/acquacalda/internal/cycles"
	"github.com/maroffo/acquacalda/internal/policy"
	"github.com/maroffo/acquacalda/internal/schedule"
	"github.com/maroffo/acquacalda/internal/tank"
)

func rome(tb testing.TB) *time.Location {
	tb.Helper()
	loc, err := time.LoadLocation("Europe/Rome")
	if err != nil {
		tb.Fatalf("load location: %v", err)
	}
	return loc
}

// testParams: night 23:00-06:00, day 09:00-16:00 on weekdays, two showers otherwise,
// weekly charge on Saturday from 14:00 for at most 8 hours.
func testParams(loc *time.Location) policy.Params {
	return policy.Params{
		Tank: tank.Params{
			Liters: 80, HeaterW: 1240, CutoffC: 90, AmbientC: 18, LossWAtCutoff: 60,
			UsableFraction: 0.85, ShowerLiters: 65, MixC: 38, MinUsefulC: 40,
		},
		Rules: schedule.Rules{
			Location:         loc,
			Night:            schedule.Window{Start: schedule.Clock{Hour: 23}, End: schedule.Clock{Hour: 6}},
			Day:              schedule.Window{Start: schedule.Clock{Hour: 9}, End: schedule.Clock{Hour: 16}},
			DayWeekdays:      []time.Weekday{time.Monday, time.Tuesday, time.Wednesday, time.Thursday, time.Friday},
			BaseShowers:      2,
			VacationTitle:    "Vacanza",
			TrainingKeywords: []string{"Allenamento"},
			People:           []string{"Persona1"},
		},
		HysteresisK:   3,
		PreheatMargin: 10 * time.Minute,
		Horizon:       24 * time.Hour,
		Step:          5 * time.Minute,
		WeeklyCharge:  policy.WeeklyCharge{Weekday: time.Saturday, Start: schedule.Clock{Hour: 14}, MaxDuration: 8 * time.Hour},
	}
}

func constInlet(c float64) func(time.Time) float64 { return func(time.Time) float64 { return c } }

// vacation keeps the policy off for the whole run, so only manual intervals heat.
func vacation(start, end time.Time) schedule.Inputs {
	return schedule.Inputs{Events: []schedule.Event{{Title: "Vacanza", Start: start.Add(-time.Hour), End: end.Add(48 * time.Hour)}}}
}

// pointAt returns the timeline point at t, which must be on the 5-minute grid.
func pointAt(t *testing.T, r Report, at time.Time) Point {
	t.Helper()
	for _, p := range r.Timeline {
		if p.At.Equal(at) {
			return p
		}
	}
	t.Fatalf("no timeline point at %v", at)
	return Point{}
}

// TestColdShowerAfterLowNeedWindow: two showers are drawn at 06:05 right after the night.
// With the full horizon the policy preheats during the night and the showers are hot; without
// look-ahead, or when the run starts too late to preheat, the draw finds a cold tank.
func TestColdShowerAfterLowNeedWindow(t *testing.T) {
	loc := rome(t)
	day := func(h, m int) time.Time { return time.Date(2026, 12, 22, h, m, 0, 0, loc) } // a Tuesday
	twoShowers := testParams(loc).Tank.ShowerWh(15) * 2

	tests := []struct {
		name         string
		horizon      time.Duration
		start        time.Time
		drawAt       time.Time
		wantCold     bool
		wantSomeHeat bool // the cold shower still found some usable heat
	}{
		{"preheat during the night", 24 * time.Hour, day(0, 0), day(6, 5), false, false},
		{"no look-ahead, heating starts when the night ends", 0, day(0, 0), day(6, 5), true, false},
		{"run starts too late to finish preheating", 24 * time.Hour, day(5, 30), day(6, 30), true, true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			p := testParams(loc)
			p.Horizon = tc.horizon
			r := Simulate(p, Inputs{
				Start: tc.start, End: day(7, 0), Step: time.Minute, InitialC: 30,
				Draws: []cycles.Draw{{At: tc.drawAt, EnergyWh: twoShowers}},
				Inlet: constInlet(15),
			})
			if math.Abs(r.DrawWh-twoShowers) > 1e-9 {
				t.Errorf("DrawWh = %v, want %v", r.DrawWh, twoShowers)
			}
			if !tc.wantCold {
				if len(r.ColdShowers) != 0 {
					t.Fatalf("cold showers = %+v, want none", r.ColdShowers)
				}
				return
			}
			if len(r.ColdShowers) != 1 {
				t.Fatalf("cold showers = %+v, want one", r.ColdShowers)
			}
			cs := r.ColdShowers[0]
			if !cs.At.Equal(tc.drawAt) || math.Abs(cs.DrawWh-twoShowers) > 1e-9 || cs.AvailableWh >= cs.DrawWh {
				t.Errorf("cold shower = %+v, want at %v drawing %.1f Wh with less available", cs, tc.drawAt, twoShowers)
			}
			if got := cs.AvailableWh > 0; got != tc.wantSomeHeat {
				t.Errorf("cold shower found usable heat %.1f Wh, want some = %v", cs.AvailableWh, tc.wantSomeHeat)
			}
		})
	}
}

// TestEnergyBalance: with a lossless tank, heat put in minus heat drawn equals the change of
// stored heat. Manual heating for exactly one hour delivers HeaterW for one hour.
func TestEnergyBalance(t *testing.T) {
	loc := rome(t)
	p := testParams(loc)
	p.Tank.LossWAtCutoff = 0
	start := time.Date(2026, 12, 22, 0, 0, 0, 0, loc)
	end := start.Add(2*time.Hour + time.Minute)
	r := Simulate(p, Inputs{
		Start: start, End: end, Step: time.Minute, InitialC: 40,
		Draws:    []cycles.Draw{{At: start.Add(90 * time.Minute), EnergyWh: 500}},
		Inlet:    constInlet(15),
		Schedule: vacation(start, end),
		Manual:   []schedule.Interval{{Start: start, End: start.Add(time.Hour)}},
	})
	if math.Abs(r.EnergyWh-1240) > 1e-6 || r.HeaterOn != time.Hour || r.DrawWh != 500 {
		t.Errorf("EnergyWh %.3f, HeaterOn %v, DrawWh %.1f; want 1240, 1h, 500", r.EnergyWh, r.HeaterOn, r.DrawWh)
	}
	c := p.Tank.CapacityWhPerK()
	final := pointAt(t, r, start.Add(2*time.Hour)).TankC
	if got := c * (final - 40); math.Abs(got-(r.EnergyWh-r.DrawWh)) > 1e-6 {
		t.Errorf("stored heat change %.3f Wh, want EnergyWh - DrawWh = %.3f", got, r.EnergyWh-r.DrawWh)
	}
	if on := pointAt(t, r, start.Add(55*time.Minute)); !on.On {
		t.Errorf("point at 00:55 = %+v, want on (manual)", on)
	}
	if off := pointAt(t, r, start.Add(time.Hour)); off.On {
		t.Errorf("point at 01:00 = %+v, want off (manual expired, vacation)", off)
	}
}

// TestFullTankCostsOnlyLosses: a tank held at the cutoff for a day absorbs only its standing
// losses (about 60 W), not the heater's nominal power for every step it is commanded on.
func TestFullTankCostsOnlyLosses(t *testing.T) {
	loc := rome(t)
	p := testParams(loc)
	start := time.Date(2026, 12, 22, 0, 0, 0, 0, loc)
	end := start.Add(24 * time.Hour)
	r := Simulate(p, Inputs{
		Start: start, End: end, Step: time.Minute, InitialC: 90,
		Inlet:    constInlet(15),
		Schedule: vacation(start, end),
		Manual:   []schedule.Interval{{Start: start, End: end}},
	})
	if math.Abs(r.EnergyWh-60*24) > 15 {
		t.Errorf("EnergyWh = %.1f, want about %d (losses at cutoff)", r.EnergyWh, 60*24)
	}
	wantOn := time.Duration(r.EnergyWh / 1240 * float64(time.Hour))
	if d := r.HeaterOn - wantOn; d.Abs() > time.Second {
		t.Errorf("HeaterOn = %v, want %v (full-power equivalent)", r.HeaterOn, wantOn)
	}
}

// TestWeeklyChargeStopsAtCutoff: the shadow tracks the cutoff, so the weekly charge stops when
// the shadow tank is full instead of running for its whole 8-hour window.
func TestWeeklyChargeStopsAtCutoff(t *testing.T) {
	loc := rome(t)
	p := testParams(loc)
	sat := func(h, m int) time.Time { return time.Date(2026, 12, 26, h, m, 0, 0, loc) }
	r := Simulate(p, Inputs{
		Start: sat(13, 0), End: sat(23, 0), Step: time.Minute, InitialC: 65,
		Inlet: constInlet(15),
	})
	if pt := pointAt(t, r, sat(13, 55)); pt.On {
		t.Errorf("before the charge window: %+v, want off", pt)
	}
	if pt := pointAt(t, r, sat(15, 0)); !pt.On {
		t.Errorf("during the charge: %+v, want on", pt)
	}
	// 65 to 90 °C at about 13 K/h takes about two hours.
	if pt := pointAt(t, r, sat(17, 0)); pt.On || pt.TankC < 89 {
		t.Errorf("after the cutoff: %+v, want off with a full tank", pt)
	}
	stored := p.Tank.CapacityWhPerK() * (90 - 65)
	if r.EnergyWh < stored || r.EnergyWh > stored+300 {
		t.Errorf("EnergyWh = %.1f, want the %.1f Wh to fill the tank plus some losses", r.EnergyWh, stored)
	}
}

// TestDeficitMinutes: from 06:00 two showers are needed and the tank is at 30 °C; it takes a
// bit over two hours of heating to reach the two-shower temperature (about 59 °C). The night
// before 06:00 needs nothing and adds no deficit.
func TestDeficitMinutes(t *testing.T) {
	loc := rome(t)
	start := time.Date(2026, 12, 22, 5, 0, 0, 0, loc)
	p := testParams(loc)
	p.Horizon = 0 // no preheat, so the deficit starts exactly at 06:00
	r := Simulate(p, Inputs{Start: start, End: start.Add(3*time.Hour + 30*time.Minute), Step: time.Minute, InitialC: 30, Inlet: constInlet(15)})
	if r.DeficitMinutes < 125 || r.DeficitMinutes > 140 {
		t.Errorf("DeficitMinutes = %d, want about 130", r.DeficitMinutes)
	}
}

func TestTimelineAndGaps(t *testing.T) {
	loc := rome(t)
	start := time.Date(2026, 12, 22, 0, 0, 0, 0, loc)
	end := start.Add(time.Hour + 2*time.Minute)
	in := Inputs{
		Start: start, End: end, Step: time.Minute, InitialC: 60, Inlet: constInlet(15),
		Gaps: []schedule.Interval{
			{Start: start.Add(-time.Hour), End: start.Add(10 * time.Minute)},
			{Start: start.Add(20 * time.Minute), End: start.Add(30 * time.Minute)},
			{Start: start.Add(-3 * time.Hour), End: start.Add(-2 * time.Hour)},
			{Start: start.Add(time.Hour), End: start.Add(5 * time.Hour)},
		},
	}
	r := Simulate(testParams(loc), in)

	if len(r.Timeline) != 13 {
		t.Fatalf("timeline has %d points, want 13 (every 5 minutes over 62 minutes)", len(r.Timeline))
	}
	for i, pt := range r.Timeline {
		if want := start.Add(time.Duration(i) * 5 * time.Minute); !pt.At.Equal(want) {
			t.Errorf("point %d at %v, want %v", i, pt.At, want)
		}
	}
	if first := r.Timeline[0]; first.TankC != 60 || first.Need != 0 || first.On {
		t.Errorf("first point = %+v, want the initial state, night need, off", first)
	}

	wantGaps := []schedule.Interval{
		{Start: start, End: start.Add(10 * time.Minute)},
		{Start: start.Add(20 * time.Minute), End: start.Add(30 * time.Minute)},
		{Start: start.Add(time.Hour), End: end},
	}
	if len(r.Gaps) != len(wantGaps) {
		t.Fatalf("gaps = %+v, want %+v", r.Gaps, wantGaps)
	}
	for i, w := range wantGaps {
		if !r.Gaps[i].Start.Equal(w.Start) || !r.Gaps[i].End.Equal(w.End) {
			t.Errorf("gap %d = %+v, want %+v", i, r.Gaps[i], w)
		}
	}
}

// TestFinalState: the report carries the state after the last step, so a caller can continue
// from where the run stopped (the decision "now" of the dry-run service).
func TestFinalState(t *testing.T) {
	loc := rome(t)
	start := time.Date(2026, 12, 22, 0, 0, 0, 0, loc)
	end := start.Add(2*time.Hour + 3*time.Minute)

	t.Run("energy balance up to the end", func(t *testing.T) {
		p := testParams(loc)
		p.Tank.LossWAtCutoff = 0
		r := Simulate(p, Inputs{
			Start: start, End: end, Step: time.Minute, InitialC: 40,
			Draws:    []cycles.Draw{{At: end.Add(-time.Minute), EnergyWh: 300}},
			Inlet:    constInlet(15),
			Schedule: vacation(start, end),
			Manual:   []schedule.Interval{{Start: start, End: end}},
		})
		c := p.Tank.CapacityWhPerK()
		if got, want := c*(r.FinalC-40), r.EnergyWh-r.DrawWh; math.Abs(got-want) > 1e-6 {
			t.Errorf("stored heat change from FinalC %.3f Wh, want EnergyWh - DrawWh = %.3f", got, want)
		}
		if !r.FinalOn {
			t.Errorf("FinalOn = false, want true (manual covers the whole run)")
		}
		if !r.LastCutoff.IsZero() {
			t.Errorf("LastCutoff = %v, want zero (started at 40 °C, never reached the cutoff)", r.LastCutoff)
		}
	})

	t.Run("off at the end, cutoff at the start", func(t *testing.T) {
		r := Simulate(testParams(loc), Inputs{
			Start: start, End: end, Step: time.Minute, InitialC: 90,
			Inlet:    constInlet(15),
			Schedule: vacation(start, end),
		})
		if r.FinalOn {
			t.Errorf("FinalOn = true, want false (vacation, no manual)")
		}
		if !r.LastCutoff.Equal(start) {
			t.Errorf("LastCutoff = %v, want the start %v (full tank)", r.LastCutoff, start)
		}
		if r.FinalC >= 90 || r.FinalC < 88 {
			t.Errorf("FinalC = %.2f, want a little below 90 after two hours of losses", r.FinalC)
		}
	})

	t.Run("cutoff reached during the run", func(t *testing.T) {
		r := Simulate(testParams(loc), Inputs{
			Start: start, End: end, Step: time.Minute, InitialC: 88,
			Inlet:    constInlet(15),
			Schedule: vacation(start, end),
			Manual:   []schedule.Interval{{Start: start, End: start.Add(30 * time.Minute)}},
		})
		if r.LastCutoff.Before(start.Add(time.Minute)) || r.LastCutoff.After(start.Add(30*time.Minute)) {
			t.Errorf("LastCutoff = %v, want within the manual half hour", r.LastCutoff)
		}
	})

	t.Run("empty run keeps the initial state", func(t *testing.T) {
		r := Simulate(testParams(loc), Inputs{Start: start, End: start, InitialC: 70, Inlet: constInlet(15)})
		if r.FinalC != 70 || r.FinalOn {
			t.Errorf("FinalC %.2f FinalOn %v, want 70 and off", r.FinalC, r.FinalOn)
		}
	})
}

// TestDrawsOutsideTheRunAreIgnored also checks that draws need not be sorted.
func TestDrawsOutsideTheRunAreIgnored(t *testing.T) {
	loc := rome(t)
	start := time.Date(2026, 12, 22, 0, 0, 0, 0, loc)
	end := start.Add(time.Hour)
	r := Simulate(testParams(loc), Inputs{
		Start: start, End: end, Step: time.Minute, InitialC: 90, Inlet: constInlet(15),
		Draws: []cycles.Draw{
			{At: end, EnergyWh: 1000},
			{At: start.Add(30 * time.Minute), EnergyWh: 200},
			{At: start.Add(-time.Minute), EnergyWh: 1000},
			{At: start, EnergyWh: 300},
		},
	})
	if r.DrawWh != 500 {
		t.Errorf("DrawWh = %v, want 500 (only draws in [Start, End))", r.DrawWh)
	}
}

// weekInputs is a busy synthetic week: draws twice a day, trainings, a trip, a manual start.
func weekInputs(loc *time.Location) Inputs {
	start := time.Date(2026, 12, 21, 0, 0, 0, 0, loc)
	var draws []cycles.Draw
	var events []schedule.Event
	for d := range 7 {
		day := start.AddDate(0, 0, d)
		draws = append(draws,
			cycles.Draw{At: day.Add(7*time.Hour + 30*time.Minute), EnergyWh: 500},
			cycles.Draw{At: day.Add(20 * time.Hour), EnergyWh: 1800},
		)
		events = append(events, schedule.Event{Title: "Allenamento", Start: day.Add(17 * time.Hour), End: day.Add(18*time.Hour + 30*time.Minute)})
	}
	events = append(events, schedule.Event{Title: "Persona1 a Roma", Start: start.AddDate(0, 0, 3), End: start.AddDate(0, 0, 5)})
	return Inputs{
		Start: start, End: start.AddDate(0, 0, 7), Step: time.Minute, InitialC: 90,
		Draws:    draws,
		Inlet:    func(t time.Time) float64 { return 10 + 3*math.Sin(float64(t.Unix())/86400*2*math.Pi) },
		Schedule: schedule.Inputs{Events: events},
		Manual:   []schedule.Interval{{Start: start.Add(50 * time.Hour), End: start.Add(52 * time.Hour)}},
	}
}

func TestSimulateWeek(t *testing.T) {
	loc := rome(t)
	r := Simulate(testParams(loc), weekInputs(loc))
	t.Logf("energy %.0f Wh, draws %.0f Wh, heater on %v, cold showers %d, deficit %d min",
		r.EnergyWh, r.DrawWh, r.HeaterOn, len(r.ColdShowers), r.DeficitMinutes)
	if len(r.Timeline) != 7*24*12 {
		t.Errorf("timeline has %d points, want %d", len(r.Timeline), 7*24*12)
	}
	// Every draw is smaller than two showers, which the policy keeps ready outside low-need windows.
	if len(r.ColdShowers) != 0 {
		t.Errorf("cold showers = %+v, want none in an ordinary week", r.ColdShowers)
	}
	if r.EnergyWh <= r.DrawWh {
		t.Errorf("EnergyWh %.0f should exceed DrawWh %.0f (losses)", r.EnergyWh, r.DrawWh)
	}
}

func BenchmarkSimulateWeek(b *testing.B) {
	loc := rome(b)
	p, in := testParams(loc), weekInputs(loc)
	for b.Loop() {
		Simulate(p, in)
	}
}

// TestLastStepIsClippedToEnd (review R6): a run of 90 seconds with one-minute steps heats for 90
// seconds, not for two full minutes.
func TestLastStepIsClippedToEnd(t *testing.T) {
	loc := rome(t)
	p := testParams(loc)
	p.Tank.LossWAtCutoff = 0
	start := time.Date(2026, 12, 22, 0, 0, 0, 0, loc)
	end := start.Add(90 * time.Second)
	r := Simulate(p, Inputs{
		Start: start, End: end, Step: time.Minute, InitialC: 40, Inlet: constInlet(15),
		Schedule: vacation(start, end),
		Manual:   []schedule.Interval{{Start: start, End: end}},
	})
	// 1240 W for 90 s = 31 Wh.
	if math.Abs(r.EnergyWh-31.0) > 1e-9 || r.HeaterOn != 90*time.Second {
		t.Errorf("EnergyWh %.4f, HeaterOn %v; want 31 Wh and 90 s", r.EnergyWh, r.HeaterOn)
	}
	if want := 40 + 31.0/p.Tank.CapacityWhPerK(); math.Abs(r.FinalC-want) > 1e-9 {
		t.Errorf("FinalC %.6f, want %.6f", r.FinalC, want)
	}
}

// TestAlwaysOn: the baseline of the savings, the water heater left on as during the dry run.
// The heater is commanded on at every step whatever the schedule says (here a vacation, which
// alone would keep it off); the thermostat still caps the tank at the cutoff.
func TestAlwaysOn(t *testing.T) {
	loc := rome(t)
	p := testParams(loc)
	p.Tank.LossWAtCutoff = 0
	start := time.Date(2026, 12, 22, 0, 0, 0, 0, loc)
	end := start.Add(12 * time.Hour)
	r := Simulate(p, Inputs{
		Start: start, End: end, Step: time.Minute, InitialC: 90, Inlet: constInlet(15),
		Draws:    []cycles.Draw{{At: start.Add(3 * time.Hour), EnergyWh: 2000}},
		Schedule: vacation(start, end),
		AlwaysOn: true,
	})
	// Lossless: the heater puts back exactly the drawn heat and the tank ends full.
	if math.Abs(r.EnergyWh-2000) > 1e-6 || math.Abs(r.FinalC-90) > 1e-9 || !r.FinalOn {
		t.Errorf("EnergyWh %.4f, FinalC %.4f, FinalOn %v; want 2000 Wh, 90 °C, on", r.EnergyWh, r.FinalC, r.FinalOn)
	}
	for _, pt := range r.Timeline {
		if !pt.On {
			t.Fatalf("point %+v is off, want always on", pt)
		}
	}
}

// TestAlwaysOnThermostatBand (review T1): left on, the heater follows its own thermostat. After
// a cutoff it waits until the tank is ThermostatBandK below the cutoff, so the tank swings in
// the band and loses less than one held at the cutoff.
func TestAlwaysOnThermostatBand(t *testing.T) {
	loc := rome(t)
	start := time.Date(2026, 12, 22, 0, 0, 0, 0, loc)
	run := func(p policy.Params, hours int, band float64, draws ...cycles.Draw) Report {
		end := start.Add(time.Duration(hours) * time.Hour)
		return Simulate(p, Inputs{
			Start: start, End: end, Step: time.Minute, InitialC: 90, Inlet: constInlet(15),
			Draws: draws, Schedule: vacation(start, end), AlwaysOn: true, ThermostatBandK: band,
		})
	}

	t.Run("standby swings in the band", func(t *testing.T) {
		p := testParams(loc)
		// 2.5 K at about 0.64 K/h: no heating for the first three hours.
		if r := run(p, 3, 2.5); r.EnergyWh != 0 || r.FinalC >= 90 || r.FinalC <= 87.5 {
			t.Errorf("first 3 h: EnergyWh %.3f, FinalC %.3f; want no heating and a tank between 87.5 and 90 °C", r.EnergyWh, r.FinalC)
		}
		r := run(p, 24, 2.5)
		lo, hi := 90.0, 0.0
		k := p.Tank.LossCoeffWPerK()
		var lossWh float64
		for _, pt := range r.Timeline {
			lo, hi = min(lo, pt.TankC), max(hi, pt.TankC)
			lossWh += k * (pt.TankC - p.Tank.AmbientC) * (5 * time.Minute).Hours()
		}
		// One step of cooling (about 0.011 K) past the band before the thermostat sees it.
		if lo < 87.5-0.02 || lo > 87.6 || hi > 90 {
			t.Errorf("tank between %.3f and %.3f °C, want it to swing from about 87.5 up to 90", lo, hi)
		}
		// At equal end state the heater put back the losses of a tank in the band (the 5-minute
		// sum is close to the model's per-minute losses), less than a tank held at 90 °C loses.
		atEnd := r.EnergyWh + p.Tank.CapacityWhPerK()*(90-r.FinalC)
		if math.Abs(atEnd-lossWh) > 2 {
			t.Errorf("energy at equal end state %.1f Wh, want the band's losses %.1f Wh", atEnd, lossWh)
		}
		if held := run(p, 24, 0); held.EnergyWh+p.Tank.CapacityWhPerK()*(90-held.FinalC) < atEnd+15 {
			t.Errorf("a tank held at the cutoff used %.1f Wh, want at least 15 Wh more than the band's %.1f Wh", held.EnergyWh, atEnd)
		}
	})

	t.Run("a draw within the band waits, a deeper one restarts", func(t *testing.T) {
		p := testParams(loc)
		p.Tank.LossWAtCutoff = 0
		c := p.Tank.CapacityWhPerK()
		small := cycles.Draw{At: start.Add(10 * time.Minute), EnergyWh: 1 * c}
		if r := run(p, 2, 2.5, small); r.EnergyWh != 0 || math.Abs(r.FinalC-89) > 1e-9 {
			t.Errorf("1 K draw: EnergyWh %.3f, FinalC %.3f; want no heating and 89 °C", r.EnergyWh, r.FinalC)
		}
		more := cycles.Draw{At: start.Add(60 * time.Minute), EnergyWh: 2 * c}
		r := run(p, 2, 2.5, small, more)
		if math.Abs(r.EnergyWh-3*c) > 1e-6 || math.Abs(r.FinalC-90) > 1e-9 {
			t.Errorf("1 K then 2 K: EnergyWh %.3f, FinalC %.3f; want %.3f Wh back and 90 °C", r.EnergyWh, r.FinalC, 3*c)
		}
		if !r.LastCutoff.After(more.At) {
			t.Errorf("last cutoff %v, want after the second draw at %v", r.LastCutoff, more.At)
		}
		// Exactly at the bottom of the band the thermostat restarts (2 K: exact in floating point).
		edge := cycles.Draw{At: start.Add(10 * time.Minute), EnergyWh: 2 * c}
		if r := run(p, 2, 2, edge); math.Abs(r.EnergyWh-2*c) > 1e-6 || math.Abs(r.FinalC-90) > 1e-9 {
			t.Errorf("2 K draw with a 2 K band: EnergyWh %.3f, FinalC %.3f; want %.3f Wh back and 90 °C", r.EnergyWh, r.FinalC, 2*c)
		}
	})
}

// TestHysteresisBand (review R1): from a cold tank the shadow heats past the required
// temperature up to the hysteresis band, because it feeds its last command back to the policy.
func TestHysteresisBand(t *testing.T) {
	loc := rome(t)
	p := testParams(loc)
	p.Tank.LossWAtCutoff = 0
	p.Horizon = 0 // the requirement is the need of now: two showers, constant on a Saturday morning
	start := time.Date(2026, 12, 26, 10, 0, 0, 0, loc)
	r := Simulate(p, Inputs{Start: start, End: start.Add(3 * time.Hour), Step: time.Minute, InitialC: 30, Inlet: constInlet(15)})
	required := p.Tank.TempFor(2, 15)
	// One minute of heating adds about 0.22 K: the heater stops within one step past the band.
	if lo, hi := required+p.HysteresisK, required+p.HysteresisK+0.25; r.FinalC < lo || r.FinalC > hi {
		t.Errorf("FinalC %.3f, want in [%.3f, %.3f] (required %.3f plus the %.0f K band)", r.FinalC, lo, hi, required, p.HysteresisK)
	}
}

// TestNoDeficitAtExactlyTheNeed (review R8): a tank holding exactly the required showers is no
// deficit.
func TestNoDeficitAtExactlyTheNeed(t *testing.T) {
	loc := rome(t)
	p := testParams(loc)
	p.Tank.LossWAtCutoff = 0
	p.Horizon = 0
	initial := p.Tank.TempFor(2, 15)
	if p.Tank.Showers(initial, 15) != 2 {
		t.Fatalf("setup: %.17g holds %.17g showers, want exactly 2", initial, p.Tank.Showers(initial, 15))
	}
	start := time.Date(2026, 12, 26, 10, 0, 0, 0, loc) // Saturday morning: two showers needed
	r := Simulate(p, Inputs{Start: start, End: start.Add(time.Hour), Step: time.Minute, InitialC: initial, Inlet: constInlet(15)})
	if r.DeficitMinutes != 0 || r.EnergyWh != 0 || r.FinalC != initial {
		t.Errorf("DeficitMinutes %d, EnergyWh %.3f, FinalC %.17g; want 0, 0 and the initial %.17g", r.DeficitMinutes, r.EnergyWh, r.FinalC, initial)
	}
	// One minute short of the need counts: the same run 0.01 K colder heats and has a deficit.
	r = Simulate(p, Inputs{Start: start, End: start.Add(time.Hour), Step: time.Minute, InitialC: initial - 0.01, Inlet: constInlet(15)})
	if r.DeficitMinutes != 1 {
		t.Errorf("DeficitMinutes %d, want 1 (one step below the need, then heated)", r.DeficitMinutes)
	}
}

// TestCutoffStepAndExactDraw pins two edges of a step: the cutoff is recorded at the end of the
// step in which the thermostat stopped the heater, and a draw equal to the usable heat is not a
// cold shower.
func TestCutoffStepAndExactDraw(t *testing.T) {
	loc := rome(t)
	p := testParams(loc)
	p.Tank.LossWAtCutoff = 0
	start := time.Date(2026, 12, 22, 0, 0, 0, 0, loc)

	// 88 to 90 °C takes 2 K * 93.04 Wh/K = 186.08 Wh; 1240 W gives 20.67 Wh a minute, so the
	// thermostat stops the heater during the tenth minute, the last one of the run (a heater
	// still commanded on a full tank would be cut again at every later step).
	r := Simulate(p, Inputs{
		Start: start, End: start.Add(10 * time.Minute), Step: time.Minute, InitialC: 88, Inlet: constInlet(15),
		Schedule: vacation(start, start.Add(time.Hour)),
		Manual:   []schedule.Interval{{Start: start, End: start.Add(10 * time.Minute)}},
	})
	if r.FinalC != 90 {
		t.Fatalf("FinalC %v, want the tank full at the end of the tenth minute", r.FinalC)
	}
	if !r.LastCutoff.Equal(start.Add(10 * time.Minute)) {
		t.Errorf("LastCutoff %v, want the end of the tenth minute %v", r.LastCutoff, start.Add(10*time.Minute))
	}

	// A lossless tank left off keeps its temperature: the draw at the start finds exactly it.
	avail := p.Tank.UsableWh(70, 15)
	r = Simulate(p, Inputs{
		Start: start, End: start.Add(10 * time.Minute), Step: time.Minute, InitialC: 70, Inlet: constInlet(15),
		Draws:    []cycles.Draw{{At: start, EnergyWh: avail}},
		Schedule: vacation(start, start.Add(time.Hour)),
	})
	if len(r.ColdShowers) != 0 {
		t.Errorf("cold showers %+v, want none for a draw equal to the usable heat", r.ColdShowers)
	}
}

// TestTimelineWithUnevenSteps: with two-minute steps the timeline takes the first step at or after
// each five-minute mark.
func TestTimelineWithUnevenSteps(t *testing.T) {
	loc := rome(t)
	start := time.Date(2026, 12, 22, 0, 0, 0, 0, loc)
	r := Simulate(testParams(loc), Inputs{Start: start, End: start.Add(20 * time.Minute), Step: 2 * time.Minute, InitialC: 60, Inlet: constInlet(15)})
	var got []int
	for _, pt := range r.Timeline {
		got = append(got, int(pt.At.Sub(start)/time.Minute))
	}
	if want := []int{0, 6, 10, 16}; !slices.Equal(got, want) {
		t.Errorf("timeline at minutes %v, want %v", got, want)
	}
}

func TestDailyBuckets(t *testing.T) {
	loc := rome(t)
	midnight := time.Date(2030, 3, 31, 0, 0, 0, 0, loc)
	start := midnight.Add(-30 * time.Second)
	end := midnight.AddDate(0, 0, 1)
	p := testParams(loc)
	for _, always := range []bool{false, true} {
		r := Simulate(p, Inputs{Start: start, End: end, Inlet: constInlet(10), InitialC: 50, AlwaysOn: always, Manual: []schedule.Interval{{Start: start, End: end}}})
		if len(r.Days) != 2 || !r.Days[1].Day.Equal(midnight) || math.Abs(r.Days[0].EnergyWh-p.Tank.HeaterW/120) > 1e-9 || math.Abs(r.Days[0].EnergyWh+r.Days[1].EnergyWh-r.EnergyWh) > 1e-8 || r.Days[1].FinalC != r.FinalC {
			t.Fatalf("daily buckets: %+v", r.Days)
		}
	}
}
