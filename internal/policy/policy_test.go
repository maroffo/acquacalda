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

// TestPreheatAcrossDST (review R2): the preheat counts real time, not wall-clock time. At 01:30
// the night ends at 06:00 on the wall clock, but on the spring night only 3.5 real hours later
// and on the autumn night 5.5. The requirement is the two-shower temperature minus what the
// heater adds in that real time, less the preheat margin.
func TestPreheatAcrossDST(t *testing.T) {
	loc := rome(t)
	p := testParams(loc)
	twoShowers := p.Tank.TempFor(2, inlet)
	margin := p.PreheatMargin.Hours()
	tests := []struct {
		name      string
		now       time.Time
		realHours float64
	}{
		{"spring night, 01:30 CET", time.Date(2027, 3, 28, 1, 30, 0, 0, loc), 3.5},
		{"autumn night, 01:30 CEST", time.Date(2027, 10, 31, 1, 30, 0, 0, loc), 5.5},
		{"ordinary night, 01:30", time.Date(2027, 3, 21, 1, 30, 0, 0, loc), 4.5},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := time.Date(tc.now.Year(), tc.now.Month(), tc.now.Day(), 6, 0, 0, 0, loc).Sub(tc.now).Hours(); got != tc.realHours {
				t.Fatalf("setup: 06:00 is %v real hours after %v, want %v", got, tc.now, tc.realHours)
			}
			d := Decide(p, State{Now: tc.now, TankC: 30, InletC: inlet})
			if d.Need.Reason != schedule.ReasonNight {
				t.Fatalf("need %+v, want the night", d.Need)
			}
			near(t, "RequiredC", d.RequiredC, twoShowers-p.Tank.HeatRateKPerHour()*(tc.realHours-margin), 1e-9)
		})
	}
}

// TestRequirementAtTheHorizonEdge (review R12): a need starting exactly at the end of the
// horizon counts.
func TestRequirementAtTheHorizonEdge(t *testing.T) {
	loc := rome(t)
	p := testParams(loc)
	p.Horizon = 2 * time.Hour
	now := time.Date(2026, 12, 22, 4, 0, 0, 0, loc) // the night ends exactly two hours later
	d := Decide(p, State{Now: now, TankC: 30, InletC: inlet})
	near(t, "RequiredC", d.RequiredC, p.Tank.TempFor(2, inlet)-p.Tank.HeatRateKPerHour()*(2-p.PreheatMargin.Hours()), 1e-9)

	p.Horizon = 2*time.Hour - p.Step // one sample short: nothing is required
	if d := Decide(p, State{Now: now, TankC: 30, InletC: inlet}); !math.IsInf(d.RequiredC, -1) {
		t.Errorf("RequiredC = %v with the need just past the horizon, want -Inf", d.RequiredC)
	}
}

// TestFullTankWithAnUnreachableRequirement (review R5): when the requirement is above the cutoff
// it is capped there; a tank at the cutoff is then as warm as it can get and the heater stays off.
func TestFullTankWithAnUnreachableRequirement(t *testing.T) {
	loc := rome(t)
	p := testParams(loc)
	now := time.Date(2026, 12, 21, 19, 0, 0, 0, loc) // base need
	for _, commanded := range []bool{false, true} {
		d := Decide(p, State{Now: now, TankC: p.Tank.CutoffC, InletC: -60, HeaterCommanded: commanded})
		if d.RequiredC != p.Tank.CutoffC || d.TargetC != p.Tank.CutoffC {
			t.Fatalf("RequiredC %v TargetC %v, want both capped at the cutoff", d.RequiredC, d.TargetC)
		}
		if d.On || d.Reason != ReasonReady {
			t.Errorf("commanded %v: on %v (%q), want off and ready", commanded, d.On, d.Reason)
		}
	}
	// Just below the cutoff the requirement is not met: heat.
	if d := Decide(p, State{Now: now, TankC: p.Tank.CutoffC - 0.01, InletC: -60}); !d.On || d.Reason != ReasonBelowRequired {
		t.Errorf("just below the cutoff: on %v (%q), want on below the requirement", d.On, d.Reason)
	}
}

// TestHysteresisCutoffMargin (review R7): once on, heating continues inside the band only up to
// half a kelvin below the cutoff, where the thermostat takes over.
func TestHysteresisCutoffMargin(t *testing.T) {
	loc := rome(t)
	now := time.Date(2026, 12, 21, 19, 0, 0, 0, loc) // base need
	p := testParams(loc)
	required := p.Tank.TempFor(2, inlet)
	p.Tank.CutoffC = required + 1 // the band (required + 3 K) reaches past the cutoff
	tests := []struct {
		name   string
		tankC  float64
		wantOn bool
	}{
		{"0.52 K below the cutoff keeps heating", p.Tank.CutoffC - 0.52, true},
		{"exactly at the margin stops", p.Tank.CutoffC - cutoffMarginK, false},
		{"0.48 K below the cutoff stops", p.Tank.CutoffC - 0.48, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			d := Decide(p, State{Now: now, TankC: tc.tankC, InletC: inlet, HeaterCommanded: true})
			if d.On != tc.wantOn {
				t.Errorf("on %v (%q) at %.2f °C with the cutoff at %.2f, want %v", d.On, d.Reason, tc.tankC, p.Tank.CutoffC, tc.wantOn)
			}
		})
	}
	// The top of the band itself, far from the cutoff: exactly required + band stops.
	p = testParams(loc)
	d := Decide(p, State{Now: now, TankC: 50, InletC: inlet})
	if got := Decide(p, State{Now: now, TankC: d.RequiredC + p.HysteresisK, InletC: inlet, HeaterCommanded: true}); got.On {
		t.Errorf("at exactly the top of the band: on (%q), want off", got.Reason)
	}
}

// TestWeeklyChargeAutumnAndUTC (review R3): the charge window is on the local wall clock, also on
// the autumn transition day, and Now may come in any location.
func TestWeeklyChargeAutumnAndUTC(t *testing.T) {
	loc := rome(t)
	tests := []struct {
		name   string
		charge WeeklyCharge
		now    time.Time
		wantOn bool
	}{
		// 31 October 2027 is a Sunday with 25 hours: 15:00 CET is 14:00 UTC.
		{"autumn Sunday 14:30, before the 15:00 start", WeeklyCharge{Weekday: time.Sunday, Start: schedule.Clock{Hour: 15}, MaxDuration: 8 * time.Hour}, time.Date(2027, 10, 31, 14, 30, 0, 0, loc), false},
		{"autumn Sunday 15:00", WeeklyCharge{Weekday: time.Sunday, Start: schedule.Clock{Hour: 15}, MaxDuration: 8 * time.Hour}, time.Date(2027, 10, 31, 15, 0, 0, 0, loc), true},
		// Saturday 23:30 UTC is Sunday 00:30 in Rome (winter): inside a Sunday 00:00 charge.
		{"Now in UTC on the previous calendar day", WeeklyCharge{Weekday: time.Sunday, Start: schedule.Clock{}, MaxDuration: 2 * time.Hour}, time.Date(2026, 12, 26, 23, 30, 0, 0, time.UTC), true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			p := testParams(loc)
			p.WeeklyCharge = tc.charge
			d := Decide(p, State{Now: tc.now, TankC: 88, InletC: inlet})
			if d.On != tc.wantOn {
				t.Errorf("at %v (%v local): on %v (%q), want %v", tc.now, tc.now.In(loc), d.On, d.Reason, tc.wantOn)
			}
		})
	}
}

func TestExtraShowers(t *testing.T) {
	p := testParams(time.UTC)
	p.Rules.Night = schedule.Window{}
	p.Rules.Day = schedule.Window{}
	p.WeeklyCharge = WeeklyCharge{}
	now := time.Unix(1800000000, 0).UTC()
	start := now.Add(17 * time.Minute)
	x := schedule.Extra{Created: now, Start: start, End: start.Add(2 * time.Hour), Count: 1, Target: 3}
	s := State{InletC: inlet, TankC: 65, Inputs: schedule.Inputs{Extras: []schedule.Extra{x}}}
	check := func(at time.Time, showers int, on bool) {
		t.Helper()
		s.Now = at
		d := Decide(p, s)
		if d.On != on || d.Need.Showers != showers || (showers == 3 && d.Need.Reason != "docce extra") {
			t.Fatalf("unexpected decision at %v: %+v", at, d)
		}
	}
	check(now.Add(-time.Second), 2, false)
	check(now, 2, true)
	check(start, 3, true)
	check(x.End, 2, false)
	s.TankC = 88
	check(start, 3, false)
	s.TankC = 65
	s.Inputs.Extras[0].Retired = now.Add(time.Minute)
	check(now, 2, true)
	check(start, 2, false)
	// Extra demand must never lower a larger ordinary requirement.
	s.Inputs.Extras[0].Retired = time.Time{}
	s.Inputs.Extras[0].Target = 1
	check(start, 2, false)
}

func TestOneShowerChange(t *testing.T) {
	p := testParams(time.UTC)
	p.Rules.Night = schedule.Window{}
	p.Rules.Day = schedule.Window{}
	p.WeeklyCharge = WeeklyCharge{}
	now := time.Unix(1800000000, 0).UTC()
	end := now.Add(4 * time.Hour)
	to := end.Add(3 * time.Hour)
	change := schedule.Change{Created: now, Start: now, End: end, To: to}
	state := State{TankC: 50, InletC: inlet, Inputs: schedule.Inputs{Changes: []schedule.Change{change}}}
	check := func(at time.Time, want int, on bool) {
		t.Helper()
		state.Now = at
		d := Decide(p, state)
		if d.Need.Showers != want || d.On != on {
			t.Fatalf("at %v: got %+v, want %d %v", at, d, want, on)
		}
	}
	check(now.Add(-time.Second), 2, true)
	check(now, 1, false)
	check(end.Add(-time.Minute), 1, true)
	check(end, 2, true)
	state.TankC = 68
	check(to.Add(-15*time.Minute), 2, true)
	check(to, 3, true)
	check(to.Add(2*time.Hour), 2, false)
	state.Inputs.Changes[0].Retired = now.Add(time.Hour)
	check(to, 2, false)
	check(now, 1, false)
	state.Inputs.Changes = []schedule.Change{change, change}
	check(now, 0, false)
	check(to, 4, true)
	state.Inputs.Changes[0].To = time.Time{}
	check(to, 3, true)
	state.Inputs.Changes[1].To = time.Time{}
	check(to, 2, false)
}
