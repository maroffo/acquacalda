// ABOUTME: Tests for the heating policy: preheat timing, hysteresis, manual override, weekly charge, timer classification
// ABOUTME: Uses the measured tank (80 L, 1240 W, about 13.3 K/h) and a synthetic household schedule

package policy

import (
	"math"
	"testing"
	"time"
	_ "time/tzdata" // the tests need Europe/Rome on any machine

	"github.com/maroffo/acquacalda/internal/schedule"
	"github.com/maroffo/acquacalda/internal/tank"
)

func rome(t *testing.T) *time.Location {
	t.Helper()
	loc, err := time.LoadLocation("Europe/Rome")
	if err != nil {
		t.Fatalf("load location: %v", err)
	}
	return loc
}

// testParams: night 23:00-06:00, day 09:00-16:00 on weekdays, two showers otherwise,
// weekly charge on Saturday from 14:00 for at most 8 hours, failsafe timers at 04:15 and 22:00.
func testParams(loc *time.Location) Params {
	return Params{
		Tank: tank.Params{
			Liters: 80, HeaterW: 1240, CutoffC: 90, AmbientC: 18, LossWAtCutoff: 60,
			UsableFraction: 0.85, ShowerLiters: 65, MixC: 38, MinUsefulC: 40,
		},
		Rules: schedule.Rules{
			Location:      loc,
			Night:         schedule.Window{Start: schedule.Clock{Hour: 23}, End: schedule.Clock{Hour: 6}},
			Day:           schedule.Window{Start: schedule.Clock{Hour: 9}, End: schedule.Clock{Hour: 16}},
			DayWeekdays:   []time.Weekday{time.Monday, time.Tuesday, time.Wednesday, time.Thursday, time.Friday},
			BaseShowers:   2,
			VacationTitle: "Vacanza",
		},
		HysteresisK:       3,
		PreheatMargin:     10 * time.Minute,
		Horizon:           24 * time.Hour,
		Step:              5 * time.Minute,
		WeeklyCharge:      WeeklyCharge{Weekday: time.Saturday, Start: schedule.Clock{Hour: 14}, MaxDuration: 8 * time.Hour},
		FailsafeTimers:    []schedule.Clock{{Hour: 4, Minute: 15}, {Hour: 22}},
		FailsafeTolerance: 3 * time.Minute,
	}
}

const inlet = 15.0

func near(t *testing.T, name string, got, want, tol float64) {
	t.Helper()
	if math.Abs(got-want) > tol {
		t.Errorf("%s = %.4f, want %.4f (tolerance %g)", name, got, want, tol)
	}
}

// TestPreheatStartsBeforeTheNightEnds: with the tank at 30 °C and two showers needed at 06:00
// (about 59 °C with eta 0.85 and inlet 15 °C), the heater must start about 2h10 + 10 min
// margin before 06:00, so around 03:40, and not earlier.
func TestPreheatStartsBeforeTheNightEnds(t *testing.T) {
	loc := rome(t)
	p := testParams(loc)
	target := p.Tank.TempFor(2, inlet)
	near(t, "two-shower temperature", target, 58.97, 0.01)

	nightEnd := time.Date(2026, 12, 22, 6, 0, 0, 0, loc)
	lead := time.Duration((target - 30) / p.Tank.HeatRateKPerHour() * float64(time.Hour))
	ideal := nightEnd.Add(-lead - p.PreheatMargin)

	var firstOn time.Time
	for now := time.Date(2026, 12, 22, 1, 0, 0, 0, loc); now.Before(nightEnd); now = now.Add(time.Minute) {
		d := Decide(p, State{Now: now, TankC: 30, InletC: inlet})
		if d.On {
			if d.Reason != ReasonBelowRequired {
				t.Fatalf("at %v reason %q, want %q", now, d.Reason, ReasonBelowRequired)
			}
			firstOn = now
			break
		}
		if d.Reason != ReasonLowNeed || d.Need.Showers != 0 {
			t.Fatalf("at %v got %+v, want off in a low-need window", now, d)
		}
	}
	if firstOn.IsZero() {
		t.Fatal("the heater never started before the end of the night")
	}
	// Sampling every 5 minutes can only delay the start, by less than one step.
	if firstOn.Before(ideal.Truncate(time.Minute)) || firstOn.After(ideal.Add(p.Step)) {
		t.Errorf("preheat started at %v, want within [%v, %v]", firstOn.In(loc), ideal.In(loc), ideal.Add(p.Step).In(loc))
	}
	// Heating at the nominal rate from the start reaches the target by the end of the night.
	reached := 30 + p.Tank.HeatRateKPerHour()*nightEnd.Sub(firstOn).Hours()
	if reached < target {
		t.Errorf("heating from %v reaches %.2f °C by 06:00, want at least %.2f", firstOn.In(loc), reached, target)
	}
}

func TestRequiredAndTarget(t *testing.T) {
	loc := rome(t)
	p := testParams(loc)
	twoShowers := p.Tank.TempFor(2, inlet)
	vacation := schedule.Inputs{Events: []schedule.Event{{
		Title: "Vacanza", Start: time.Date(2026, 12, 20, 0, 0, 0, 0, loc), End: time.Date(2026, 12, 30, 0, 0, 0, 0, loc),
	}}}

	tests := []struct {
		name         string
		now          time.Time
		inlet        float64
		in           schedule.Inputs
		wantRequired float64
		wantNeed     schedule.Need
	}{
		{"base need, the present dominates", time.Date(2026, 12, 21, 19, 0, 0, 0, loc), inlet, schedule.Inputs{}, twoShowers, schedule.Need{Showers: 2, Reason: schedule.ReasonBase}},
		{"day window, preheat for 16:00 decayed by 4 hours", time.Date(2026, 12, 21, 12, 0, 0, 0, loc), inlet, schedule.Inputs{},
			twoShowers - p.Tank.HeatRateKPerHour()*(4-10.0/60), schedule.Need{Showers: 0, Reason: schedule.ReasonDay}},
		{"no requirement in the horizon", time.Date(2026, 12, 22, 12, 0, 0, 0, loc), inlet, vacation, math.Inf(-1), schedule.Need{Showers: 0, Reason: schedule.ReasonVacation}},
		{"capped at the cutoff", time.Date(2026, 12, 21, 19, 0, 0, 0, loc), -60, schedule.Inputs{}, 90, schedule.Need{Showers: 2, Reason: schedule.ReasonBase}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			d := Decide(p, State{Now: tc.now, TankC: 50, InletC: tc.inlet, Inputs: tc.in})
			if d.Need != tc.wantNeed {
				t.Errorf("Need = %+v, want %+v", d.Need, tc.wantNeed)
			}
			if math.IsInf(tc.wantRequired, -1) {
				if !math.IsInf(d.RequiredC, -1) || !math.IsInf(d.TargetC, -1) {
					t.Errorf("RequiredC, TargetC = %v, %v, want -Inf, -Inf", d.RequiredC, d.TargetC)
				}
				return
			}
			near(t, "RequiredC", d.RequiredC, tc.wantRequired, 1e-9)
			near(t, "TargetC", d.TargetC, min(tc.wantRequired+p.HysteresisK, p.Tank.CutoffC), 1e-9)
		})
	}
}

func TestHysteresis(t *testing.T) {
	loc := rome(t)
	now := time.Date(2026, 12, 21, 19, 0, 0, 0, loc) // base need, RequiredC is the two-shower temperature
	required := testParams(loc).Tank.TempFor(2, inlet)

	tests := []struct {
		name       string
		cutoffC    float64
		tankC      float64
		commanded  bool
		wantOn     bool
		wantReason string
	}{
		{"below required starts", 90, required - 1, false, true, ReasonBelowRequired},
		{"below required keeps going", 90, required - 1, true, true, ReasonBelowRequired},
		{"inside the band keeps heating", 90, required + 1, true, true, ReasonHysteresis},
		{"inside the band does not start", 90, required + 1, false, false, ReasonReady},
		{"at the top of the band stops", 90, required + 3, true, false, ReasonReady},
		{"near the cutoff stops", required + 1, required + 0.6, true, false, ReasonReady},
		{"just below the cutoff margin keeps heating", required + 1, required + 0.4, true, true, ReasonHysteresis},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			p := testParams(loc)
			p.Tank.CutoffC = tc.cutoffC
			d := Decide(p, State{Now: now, TankC: tc.tankC, InletC: inlet, HeaterCommanded: tc.commanded})
			if d.On != tc.wantOn || d.Reason != tc.wantReason {
				t.Errorf("Decide = on %v %q, want on %v %q", d.On, d.Reason, tc.wantOn, tc.wantReason)
			}
		})
	}
}

func TestLowNeedWindowIsOff(t *testing.T) {
	loc := rome(t)
	d := Decide(testParams(loc), State{Now: time.Date(2026, 12, 21, 12, 0, 0, 0, loc), TankC: 45, InletC: inlet, HeaterCommanded: true})
	if d.On || d.Reason != ReasonLowNeed {
		t.Errorf("Decide = on %v %q, want off %q", d.On, d.Reason, ReasonLowNeed)
	}
}

func TestManual(t *testing.T) {
	loc := rome(t)
	now := time.Date(2026, 12, 21, 12, 0, 0, 0, loc) // day window, the policy alone would stay off
	tests := []struct {
		name       string
		until      time.Time
		wantOn     bool
		wantReason string
	}{
		{"active override", now.Add(time.Hour), true, ReasonManual},
		{"override expiring now", now, false, ReasonLowNeed},
		{"expired override", now.Add(-time.Minute), false, ReasonLowNeed},
		{"no override", time.Time{}, false, ReasonLowNeed},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			d := Decide(testParams(loc), State{Now: now, TankC: 89, InletC: inlet, ManualUntil: tc.until})
			if d.On != tc.wantOn || d.Reason != tc.wantReason {
				t.Errorf("Decide = on %v %q, want on %v %q", d.On, d.Reason, tc.wantOn, tc.wantReason)
			}
		})
	}
}

func TestWeeklyCharge(t *testing.T) {
	loc := rome(t)
	sat := func(h, m int) time.Time { return time.Date(2026, 12, 26, h, m, 0, 0, loc) }
	if sat(0, 0).Weekday() != time.Saturday {
		t.Fatal("2026-12-26 is not a Saturday")
	}
	tests := []struct {
		name       string
		mutate     func(*Params)
		now        time.Time
		lastCutoff time.Time
		manual     time.Time
		wantOn     bool
		wantReason string
	}{
		{"before the window", nil, sat(13, 59), sat(8, 0), time.Time{}, false, ReasonReady},
		{"window start", nil, sat(14, 0), sat(8, 0), time.Time{}, true, ReasonWeeklyCharge},
		{"no cutoff ever seen", nil, sat(15, 0), time.Time{}, time.Time{}, true, ReasonWeeklyCharge},
		{"last minute of the window", nil, sat(21, 59), sat(8, 0), time.Time{}, true, ReasonWeeklyCharge},
		{"window expired", nil, sat(22, 0), sat(8, 0), time.Time{}, false, ReasonReady},
		{"cutoff inside the window ends it", nil, sat(15, 0), sat(14, 30), time.Time{}, false, ReasonReady},
		{"cutoff exactly at the window start ends it", nil, sat(15, 0), sat(14, 0), time.Time{}, false, ReasonReady},
		{"last week's window is over", nil, time.Date(2026, 12, 25, 17, 0, 0, 0, loc), time.Time{}, time.Time{}, false, ReasonReady},
		{"manual wins", nil, sat(15, 0), time.Time{}, sat(16, 0), true, ReasonManual},
		{"disabled with no duration", func(p *Params) { p.WeeklyCharge.MaxDuration = 0 }, sat(15, 0), time.Time{}, time.Time{}, false, ReasonReady},
		{"window across midnight", func(p *Params) {
			p.WeeklyCharge = WeeklyCharge{Weekday: time.Sunday, Start: schedule.Clock{Hour: 20}, MaxDuration: 8 * time.Hour}
		}, time.Date(2026, 12, 28, 1, 0, 0, 0, loc), sat(8, 0), time.Time{}, true, ReasonWeeklyCharge},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			p := testParams(loc)
			if tc.mutate != nil {
				tc.mutate(&p)
			}
			// A full tank outside low-need windows: without the charge the policy stays off.
			d := Decide(p, State{Now: tc.now, TankC: 88, InletC: inlet, LastCutoff: tc.lastCutoff, ManualUntil: tc.manual})
			if d.On != tc.wantOn || d.Reason != tc.wantReason {
				t.Errorf("Decide = on %v %q, want on %v %q", d.On, d.Reason, tc.wantOn, tc.wantReason)
			}
		})
	}
}

// TestWeeklyChargeDST: a charge starting at 01:00 on the spring transition day lasts two real
// hours, so it ends at 04:00 CEST (02:00 UTC), not at 03:00 on the wall clock.
func TestWeeklyChargeDST(t *testing.T) {
	loc := rome(t)
	p := testParams(loc)
	p.WeeklyCharge = WeeklyCharge{Weekday: time.Sunday, Start: schedule.Clock{Hour: 1}, MaxDuration: 2 * time.Hour}
	tests := []struct {
		now    time.Time
		wantOn bool
	}{
		{time.Date(2027, 3, 28, 0, 0, 0, 0, time.UTC), true},    // 01:00 CET
		{time.Date(2027, 3, 28, 1, 30, 0, 0, time.UTC), true},   // 03:30 CEST
		{time.Date(2027, 3, 28, 1, 59, 0, 0, time.UTC), true},   // 03:59 CEST
		{time.Date(2027, 3, 28, 2, 0, 0, 0, time.UTC), false},   // 04:00 CEST
		{time.Date(2027, 3, 27, 23, 59, 0, 0, time.UTC), false}, // 00:59 CET
	}
	for _, tc := range tests {
		d := Decide(p, State{Now: tc.now, TankC: 88, InletC: inlet})
		if d.On != tc.wantOn {
			t.Errorf("at %v on = %v (%q), want %v", tc.now.In(loc), d.On, d.Reason, tc.wantOn)
		}
	}
}

func TestClassifyOn(t *testing.T) {
	loc := rome(t)
	day := func(h, m, s int) time.Time { return time.Date(2026, 12, 21, h, m, s, 0, loc) }
	tests := []struct {
		name   string
		mutate func(*Params)
		at     time.Time
		want   Source
	}{
		{"exactly on a timer", nil, day(4, 15, 0), SourceTimer},
		{"early edge included", nil, day(4, 12, 0), SourceTimer},
		{"late edge included", nil, day(4, 18, 0), SourceTimer},
		{"just after the tolerance", nil, day(4, 18, 1), SourceManual},
		{"just before the tolerance", nil, day(5, 26, 59), SourceManual},
		{"other timer", nil, day(22, 1, 0), SourceTimer},
		{"far from any timer", nil, day(12, 0, 0), SourceManual},
		{"timer just before midnight", func(p *Params) { p.FailsafeTimers = []schedule.Clock{{Hour: 23, Minute: 59}} },
			time.Date(2026, 12, 22, 0, 1, 0, 0, loc), SourceTimer},
		{"timer just after midnight", func(p *Params) { p.FailsafeTimers = []schedule.Clock{{Hour: 0, Minute: 1}} },
			day(23, 59, 0), SourceTimer},
		{"no timers", func(p *Params) { p.FailsafeTimers = nil }, day(4, 15, 0), SourceManual},
		{"timer in local time, not UTC", nil, time.Date(2026, 12, 21, 4, 15, 0, 0, time.UTC), SourceManual},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			p := testParams(loc)
			if tc.mutate != nil {
				tc.mutate(&p)
			}
			if got := ClassifyOn(p, tc.at); got != tc.want {
				t.Errorf("ClassifyOn(%v) = %q, want %q", tc.at, got, tc.want)
			}
		})
	}
}

func TestDecideWithoutSamplingStep(t *testing.T) {
	loc := rome(t)
	p := testParams(loc)
	p.Step = 0
	d := Decide(p, State{Now: time.Date(2026, 12, 21, 19, 0, 0, 0, loc), TankC: 50, InletC: inlet})
	near(t, "RequiredC with only the present", d.RequiredC, p.Tank.TempFor(2, inlet), 1e-9)
}

// bruteRequired is the definition of RequiredC, sampling the whole horizon with no shortcut.
func bruteRequired(p Params, s State) float64 {
	best := math.Inf(-1)
	for off := time.Duration(0); off <= p.Horizon; off += p.Step {
		showers := p.Rules.Floor(s.Now.Add(off), s.Inputs).Showers
		v := p.Tank.TempFor(float64(showers), s.InletC) - p.Tank.HeatRateKPerHour()*max(0, off.Hours()-p.PreheatMargin.Hours())
		best = max(best, v)
	}
	return min(best, p.Tank.CutoffC)
}

// TestRequiredMatchesFullScan: Decide may stop scanning the horizon early, but its RequiredC
// must equal a full scan across a week with trainings, a trip and a vacation. The trip ends on
// a Saturday morning, so the floor rises from one shower to the base while heating is still
// needed: the case where stopping too early would miss the maximum. Sampling every 7 minutes
// walks through every alignment with the 5-minute horizon grid.
func TestRequiredMatchesFullScan(t *testing.T) {
	loc := rome(t)
	start := time.Date(2026, 12, 21, 0, 0, 0, 0, loc)
	var events []schedule.Event
	for d := range 7 {
		day := start.AddDate(0, 0, d)
		events = append(events, schedule.Event{Title: "Allenamento", Start: day.Add(17 * time.Hour), End: day.Add(18*time.Hour + 30*time.Minute)})
	}
	events = append(events,
		schedule.Event{Title: "Persona1 a Roma", Start: start.AddDate(0, 0, 3).Add(19 * time.Hour), End: start.AddDate(0, 0, 5).Add(10*time.Hour + 37*time.Minute)},
		schedule.Event{Title: "Vacanza", Start: start.AddDate(0, 0, 6).Add(time.Hour), End: start.AddDate(0, 0, 6).Add(15 * time.Hour)},
	)
	for _, base := range []int{0, 1, 2} {
		p := testParams(loc)
		p.Rules.BaseShowers = base
		p.Rules.TrainingKeywords = []string{"Allenamento"}
		p.Rules.People = []string{"Persona1"}
		for now := start; now.Before(start.AddDate(0, 0, 7)); now = now.Add(7 * time.Minute) {
			inletC := 5 + float64(now.Hour())/2
			s := State{Now: now, TankC: 50, InletC: inletC, Inputs: schedule.Inputs{Events: events}}
			got, want := Decide(p, s).RequiredC, bruteRequired(p, s)
			if got != want && !(math.IsInf(got, -1) && math.IsInf(want, -1)) {
				t.Fatalf("base %d at %v: RequiredC = %v, full scan gives %v", base, now.In(loc), got, want)
			}
		}
	}
}
