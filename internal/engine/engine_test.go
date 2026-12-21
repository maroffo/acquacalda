// ABOUTME: Tests for the engine: config mapping, shadow runs over stored samples, gaps, inlet lookup, energy and JSON safety
// ABOUTME: Uses a temporary store filled with synthetic always-on samples and an in-memory outdoor series

package engine

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
	_ "time/tzdata" // Europe/Rome on any machine

	"github.com/maroffo/acquacalda/internal/config"
	"github.com/maroffo/acquacalda/internal/cycles"
	"github.com/maroffo/acquacalda/internal/policy"
	"github.com/maroffo/acquacalda/internal/schedule"
	"github.com/maroffo/acquacalda/internal/shadow"
	"github.com/maroffo/acquacalda/internal/store"
	"github.com/maroffo/acquacalda/internal/synth"
	"github.com/maroffo/acquacalda/internal/termometri"
)

// monday is a Monday at midnight UTC; the tests evaluate the schedule in UTC.
var monday = time.Date(2030, 1, 7, 0, 0, 0, 0, time.UTC)

func hm(day, h, m int) time.Time {
	return monday.AddDate(0, 0, day).Add(time.Duration(h)*time.Hour + time.Duration(m)*time.Minute)
}

// testConfig: night 23:00-06:00, day 08:00-16:20 on weekdays, two showers otherwise; the
// thermostat band is synth.Default's 3 K.
func testConfig() config.Config {
	return config.Config{
		Mode:     config.ModeDryRun,
		Listen:   "127.0.0.1:8765",
		Database: "/nonexistent/acquacalda.sqlite",
		Plug:     config.Plug{Host: "plug.invalid", KeychainService: "test-service", PollInterval: 30 * time.Second, Timeout: 5 * time.Second},
		Termometri: config.Termometri{
			Database: "/nonexistent/history.sqlite", OutdoorSensorID: "outdoor-test", FallbackInletC: 5,
		},
		Tank:   config.Tank{Liters: 80, HeaterW: 1240, CutoffC: 90, AmbientC: 18, LossWAtCutoff: 60, UsableFraction: 0.85, ThermostatBandK: 3},
		Shower: config.Shower{Liters: 65, MixC: 38, MinUsefulC: 40, BaseCount: 2},
		Schedule: config.Schedule{
			Night: config.Window{Start: config.Clock{Hour: 23}, End: config.Clock{Hour: 6}},
			Day: config.DayWindow{
				Start: config.Clock{Hour: 8}, End: config.Clock{Hour: 16, Minute: 20},
				Weekdays: []time.Weekday{time.Monday, time.Tuesday, time.Wednesday, time.Thursday, time.Friday},
			},
			WeeklyFullCharge:  config.WeeklyCharge{Weekday: time.Sunday, Start: config.Clock{Hour: 15}, MaxDuration: 8 * time.Hour},
			FailsafeTimers:    []config.Clock{{Hour: 5}, {Hour: 20, Minute: 30}},
			FailsafeTolerance: 3 * time.Minute,
			ManualOverride:    2 * time.Hour,
			HysteresisK:       3,
			PreheatMargin:     10 * time.Minute,
			Horizon:           24 * time.Hour,
		},
		Calendar:        config.Calendar{VacationTitle: "Vacanza", TrainingKeywords: []string{"Allenamento"}, People: []string{"Persona1"}},
		TariffEURPerKWh: 0.30,
	}
}

func openStore(t *testing.T) *store.Store {
	t.Helper()
	s, err := store.Open(filepath.Join(t.TempDir(), "acquacalda.sqlite"))
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

func insert(t *testing.T, s *store.Store, samples []store.Sample) {
	t.Helper()
	for _, x := range samples {
		if err := s.InsertSample(t.Context(), x); err != nil {
			t.Fatal(err)
		}
	}
}

// fakeOutdoor serves a fixed series, or an error.
type fakeOutdoor struct {
	points []termometri.Point
	err    error
	mu     sync.Mutex
	asked  []string
}

func (f *fakeOutdoor) OutdoorSeries(_ context.Context, sensorID string, from, to time.Time) ([]termometri.Point, error) {
	f.mu.Lock()
	f.asked = append(f.asked, sensorID)
	f.mu.Unlock()
	if f.err != nil {
		return nil, f.err
	}
	var out []termometri.Point
	for _, p := range f.points {
		if !p.At.Before(from) && p.At.Before(to) {
			out = append(out, p)
		}
	}
	return out, nil
}

func constOutdoor(from, to time.Time, celsius float64) *fakeOutdoor {
	f := &fakeOutdoor{}
	for t := from; t.Before(to); t = t.Add(10 * time.Minute) {
		f.points = append(f.points, termometri.Point{At: t, Celsius: celsius})
	}
	return f
}

func deps(s *store.Store, outdoor Outdoor) Deps {
	return Deps{Config: testConfig(), Store: s, Outdoor: outdoor, Location: time.UTC}
}

// twoDays: always-on samples from Monday to Wednesday. Monday at 07:00 two showers drain the
// tank, so the shadow sits near its two-shower minimum through the day window; a big draw right
// after the window ends (16:23) is more than that minimum holds; an ordinary long shower on
// Tuesday at 07:30 finds a ready tank.
func twoDays() synth.Scenario {
	s := synth.Default(monday, monday.AddDate(0, 0, 2))
	s.Draws = []cycles.Draw{
		{At: hm(0, 7, 0), EnergyWh: 3000},
		{At: hm(0, 16, 23), EnergyWh: 5500},
		{At: hm(1, 7, 30), EnergyWh: 2400},
	}
	return s
}

func near(a, b time.Time, tol time.Duration) bool { return a.Sub(b).Abs() <= tol }

// sameIntervals compares instants, not locations: the store returns local times.
func sameIntervals(a, b []Interval) bool {
	return slices.EqualFunc(a, b, func(x, y Interval) bool { return x.Start.Equal(y.Start) && x.End.Equal(y.End) })
}

func TestParams(t *testing.T) {
	t.Parallel()
	cfg := testConfig()
	loc := time.FixedZone("test", 3600)
	p := Params(cfg, loc)

	if p.Tank.Liters != 80 || p.Tank.HeaterW != 1240 || p.Tank.CutoffC != 90 || p.Tank.AmbientC != 18 ||
		p.Tank.LossWAtCutoff != 60 || p.Tank.UsableFraction != 0.85 {
		t.Errorf("tank = %+v, want the configured tank", p.Tank)
	}
	if p.Tank.ShowerLiters != 65 || p.Tank.MixC != 38 || p.Tank.MinUsefulC != 40 {
		t.Errorf("tank shower fields = %+v, want the configured shower", p.Tank)
	}
	r := p.Rules
	if r.Location != loc || r.BaseShowers != 2 || r.VacationTitle != "Vacanza" ||
		!slices.Equal(r.TrainingKeywords, []string{"Allenamento"}) || !slices.Equal(r.People, []string{"Persona1"}) {
		t.Errorf("rules = %+v, want the configured calendar, base 2, the given location", r)
	}
	if r.Night != (schedule.Window{Start: schedule.Clock{Hour: 23}, End: schedule.Clock{Hour: 6}}) ||
		r.Day != (schedule.Window{Start: schedule.Clock{Hour: 8}, End: schedule.Clock{Hour: 16, Minute: 20}}) ||
		len(r.DayWeekdays) != 5 {
		t.Errorf("windows = %+v %+v %v, want night 23-06, day 08-17 on five weekdays", r.Night, r.Day, r.DayWeekdays)
	}
	if p.HysteresisK != 3 || p.PreheatMargin != 10*time.Minute || p.Horizon != 24*time.Hour || p.Step != 5*time.Minute {
		t.Errorf("tuning = %v %v %v %v, want 3 K, 10m, 24h, step 5m", p.HysteresisK, p.PreheatMargin, p.Horizon, p.Step)
	}
	if p.WeeklyCharge != (policy.WeeklyCharge{Weekday: time.Sunday, Start: schedule.Clock{Hour: 15}, MaxDuration: 8 * time.Hour}) {
		t.Errorf("weekly charge = %+v", p.WeeklyCharge)
	}
	if !slices.Equal(p.FailsafeTimers, []schedule.Clock{{Hour: 5}, {Hour: 20, Minute: 30}}) || p.FailsafeTolerance != 3*time.Minute {
		t.Errorf("failsafe = %v ±%v", p.FailsafeTimers, p.FailsafeTolerance)
	}
	if Params(cfg, nil).Rules.Location != time.Local {
		t.Errorf("nil location should map to time.Local")
	}
}

func TestFractions(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name       string
		requested  []float64
		configured float64
		want       []float64
		wantErr    bool
	}{
		{"defaults around the configured value", nil, 0.85, []float64{0.7, 0.85, 1}, false},
		{"configured equals a default", nil, 0.7, []float64{0.7, 1}, false},
		{"configured is one", nil, 1, []float64{0.7, 1}, false},
		{"requested list gets the configured value", []float64{0.9, 0.5, 0.9}, 0.85, []float64{0.5, 0.85, 0.9}, false},
		{"zero is invalid", []float64{0}, 0.85, nil, true},
		{"above one is invalid", []float64{1.2}, 0.85, nil, true},
		{"NaN is invalid", []float64{math.NaN()}, 0.85, nil, true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := fractions(tc.requested, tc.configured)
			if (err != nil) != tc.wantErr {
				t.Fatalf("err = %v, want error %v", err, tc.wantErr)
			}
			if !slices.Equal(got, tc.want) {
				t.Errorf("fractions = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestEnergyWh(t *testing.T) {
	t.Parallel()
	s := func(sec int, w float64) store.Sample {
		return store.Sample{At: monday.Add(time.Duration(sec) * time.Second), On: true, PowerW: w}
	}
	samples := []store.Sample{s(0, 1000), s(30, 1000), s(60, 1000), s(360, 2000)}
	// 30 s + 30 s + 90 s (the 300 s interval is capped) at 1000 W; the last sample has no interval.
	if got, want := EnergyWh(samples), 1000*150.0/3600; math.Abs(got-want) > 1e-9 {
		t.Errorf("EnergyWh = %v, want %v", got, want)
	}
	if EnergyWh(nil) != 0 || EnergyWh(samples[:1]) != 0 {
		t.Errorf("no interval should give zero energy")
	}
}

func TestEvaluateTwoDays(t *testing.T) {
	t.Parallel()
	st := openStore(t)
	sc := twoDays()
	samples := sc.Samples()
	insert(t, st, samples)
	outdoor := constOutdoor(monday.Add(-3*time.Hour), monday.AddDate(0, 0, 3), 10)
	end := samples[len(samples)-1].At
	now := end

	res, err := Evaluate(t.Context(), deps(st, outdoor), monday, monday.AddDate(0, 0, 2), now, nil)
	if err != nil {
		t.Fatalf("Evaluate: %v", err)
	}
	if !res.EnoughData || res.Message != "" {
		t.Fatalf("EnoughData %v, message %q; want enough data", res.EnoughData, res.Message)
	}
	if res.Samples != len(samples) {
		t.Errorf("Samples = %d, want %d", res.Samples, len(samples))
	}
	if !slices.Equal(outdoor.asked, []string{"outdoor-test"}) {
		t.Errorf("outdoor asked for %v, want the configured sensor once", outdoor.asked)
	}

	// The shadow starts where the tank is first known to be full.
	var first *Cycle
	for i := range res.Cycles {
		if res.Cycles[i].EndedByCutoff {
			first = &res.Cycles[i]
			break
		}
	}
	if first == nil || !res.Start.Equal(first.End) {
		t.Fatalf("shadow start %v, want the end of the first cutoff cycle %+v", res.Start, first)
	}
	if !res.End.Equal(end) {
		t.Errorf("shadow end %v, want the last sample %v", res.End, end)
	}
	if want := (Interval{Start: samples[0].At, End: res.Start}); !sameIntervals([]Interval{res.NotSimulated}, []Interval{want}) {
		t.Errorf("not simulated %+v, want %+v (first sample to shadow start)", res.NotSimulated, want)
	}
	if len(res.Gaps) != 0 {
		t.Errorf("gaps = %+v, want none in clean data", res.Gaps)
	}

	if len(res.Draws) != len(sc.Draws) {
		t.Fatalf("draws = %+v, want the %d planned draws", res.Draws, len(sc.Draws))
	}
	for i, want := range sc.Draws {
		d := res.Draws[i]
		if !near(d.At, want.At, 5*time.Minute) || math.Abs(d.KWh*1000-want.EnergyWh) > 0.15*want.EnergyWh {
			t.Errorf("draw %d = %+v, want about %.1f kWh near %v", i, d, want.EnergyWh/1000, want.At)
		}
	}
	var withDraw int
	for _, c := range res.Cycles {
		if c.DrawKWh > 0 {
			withDraw++
		}
		if math.Abs(c.EUR-c.KWh*0.30) > 1e-9 || c.Minutes <= 0 {
			t.Errorf("cycle %+v: euro or duration inconsistent", c)
		}
	}
	if withDraw != len(sc.Draws) {
		t.Errorf("%d cycles carry a draw, want %d", withDraw, len(sc.Draws))
	}

	// Real energy: the same integration as the cycles, from the shadow start to the data end.
	i0, _ := slices.BinarySearchFunc(samples, res.Start, func(x store.Sample, t time.Time) int { return x.At.Compare(t) })
	if want := EnergyWh(samples[i0:]) / 1000; math.Abs(res.Real.KWh-want) > 1e-9 || math.Abs(res.Real.EUR-want*0.30) > 1e-9 {
		t.Errorf("real = %+v, want %.4f kWh", res.Real, want)
	}

	if len(res.Shadows) != 3 {
		t.Fatalf("got %d shadows, want 3", len(res.Shadows))
	}
	// The synthetic tank follows the model, and the baseline models its 3 K thermostat band. The
	// inference charges every draw with the losses at the cutoff, while the tank is colder after
	// it: the inferred draws come out a little short, and that shortfall is the model error.
	var planned, inferred float64
	for i, want := range sc.Draws {
		planned += want.EnergyWh / 1000
		inferred += res.Draws[i].KWh
	}
	b := res.Baseline
	if b.KWh <= 0 || b.FinalC < 90-3-0.02 || b.FinalC > 90 || math.Abs(b.EUR-b.KWh*0.30) > 1e-9 {
		t.Errorf("baseline %+v, want a simulated tank within its 3 K band below the cutoff", b)
	}
	if short := planned - inferred; short <= 0 || math.Abs(b.ModelErrorKWh-short) > 0.05 {
		t.Errorf("model error %.3f kWh, want the draws' shortfall %.3f kWh within 0.05", b.ModelErrorKWh, short)
	}
	if b.ModelErrorPercent == nil || math.Abs(*b.ModelErrorPercent-100*b.ModelErrorKWh/b.KWh) > 1e-9 {
		t.Errorf("model error percent %v, want %.3f", b.ModelErrorPercent, 100*b.ModelErrorKWh/b.KWh)
	}
	// The real tank restarts 3 K below the cutoff: at the end it is between 87 and 90 °C.
	if res.RealEndC < 86.9 || res.RealEndC > 90 {
		t.Errorf("real end temperature %.2f °C, want between 87 and 90", res.RealEndC)
	}
	var primary *Shadow
	for i, sh := range res.Shadows {
		if want := []float64{0.7, 0.85, 1}[i]; sh.UsableFraction != want {
			t.Errorf("shadow %d fraction %v, want %v", i, sh.UsableFraction, want)
		}
		if sh.Primary {
			if primary != nil {
				t.Errorf("more than one primary shadow")
			}
			primary = &res.Shadows[i]
		}
		// The arithmetic is pinned by TestComparisonLiteral; here only its direction: every
		// shadow ends colder than the always-on baseline, so it is charged heat, and saves less
		// than the raw difference.
		if sh.FinalC >= res.Baseline.FinalC || sh.AdjustedKWh <= sh.KWh || sh.SavedKWh >= res.Baseline.KWh-sh.KWh || sh.SavedKWh <= 0 {
			t.Errorf("shadow %v: %+v with the baseline %+v: want a colder shadow charged for it, saving something", sh.UsableFraction, sh, res.Baseline)
		}
		// The big draw right after the day window is more than any shadow keeps ready.
		if !slices.ContainsFunc(sh.ColdShowers, func(c ColdShower) bool { return near(c.At, hm(0, 16, 23), 5*time.Minute) }) {
			t.Errorf("shadow %v: cold showers %+v, want one near Monday 16:23", sh.UsableFraction, sh.ColdShowers)
		}
	}
	if primary == nil || primary.UsableFraction != 0.85 {
		t.Fatalf("primary shadow = %+v, want the configured fraction", primary)
	}
	if slices.ContainsFunc(primary.ColdShowers, func(c ColdShower) bool { return near(c.At, hm(1, 7, 30), 5*time.Minute) }) {
		t.Errorf("primary: the ordinary shower on Tuesday morning should find a ready tank: %+v", primary.ColdShowers)
	}
	if primary.KWh <= 0 || primary.KWh >= res.Real.KWh {
		t.Errorf("primary shadow %.2f kWh, want positive and below the real %.2f kWh", primary.KWh, res.Real.KWh)
	}
	if n := len(res.Timeline); n == 0 || !res.Timeline[0].At.Equal(res.Start) {
		t.Errorf("timeline should be the primary shadow's, starting at the shadow start")
	}

	d := res.Decision
	if d == nil {
		t.Fatal("no decision")
	}
	if !d.At.Equal(now) || d.TankC == nil || math.Abs(*d.TankC-primary.FinalC) > 1e-9 {
		t.Errorf("decision %+v, want at now with the primary's final temperature %.2f", d, primary.FinalC)
	}
	if d.InletC == nil || *d.InletC != 10 {
		t.Errorf("decision inlet %v, want 10 from the outdoor series", d.InletC)
	}
	if d.Need != 0 || d.NeedReason != schedule.ReasonNight {
		t.Errorf("decision need %d (%s), want 0 at night", d.Need, d.NeedReason)
	}
	if d.RequiredC == nil || d.Showers == nil {
		t.Errorf("decision required %v showers %v, want both (two showers needed at 06:00)", d.RequiredC, d.Showers)
	}
	if _, err := json.Marshal(res); err != nil {
		t.Errorf("json.Marshal: %v", err)
	}
}

func TestEvaluateNotEnoughData(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		samples []store.Sample
	}{
		{"no samples", nil},
		{"idle only", synth.Scenario{Tank: synth.Default(monday, monday).Tank, RestartK: 100, Start: monday, End: monday.Add(time.Hour), Every: 30 * time.Second, StartC: 90}.Samples()},
		{"heating never stops", func() []store.Sample {
			sc := synth.Default(monday, monday.Add(time.Hour))
			sc.StartC = 20
			return sc.Samples()
		}()},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			st := openStore(t)
			insert(t, st, tc.samples)
			res, err := Evaluate(t.Context(), deps(st, nil), monday, monday.AddDate(0, 0, 1), monday.Add(time.Hour), nil)
			if err != nil {
				t.Fatalf("Evaluate: %v", err)
			}
			if res.EnoughData || res.Message == "" || res.Decision != nil || len(res.Shadows) != 0 {
				t.Errorf("result %+v, want not enough data with a message and no decision", res)
			}
			if res.Samples != len(tc.samples) {
				t.Errorf("Samples = %d, want %d", res.Samples, len(tc.samples))
			}
			want := Interval{}
			if n := len(tc.samples); n > 0 {
				want = Interval{Start: tc.samples[0].At, End: tc.samples[n-1].At}
			}
			if !sameIntervals([]Interval{res.NotSimulated}, []Interval{want}) {
				t.Errorf("not simulated %+v, want %+v (all the data)", res.NotSimulated, want)
			}
			if _, err := json.Marshal(res); err != nil {
				t.Errorf("json.Marshal: %v", err)
			}
		})
	}
}

// manual builds samples every 30 s from `from`, power and plug state given by fn.
func manual(from time.Time, n int, fn func(i int) (on bool, w float64)) []store.Sample {
	out := make([]store.Sample, n)
	for i := range out {
		on, w := fn(i)
		out[i] = store.Sample{At: from.Add(time.Duration(i) * 30 * time.Second), On: on, PowerW: w}
	}
	return out
}

func TestEvaluateTrailingGaps(t *testing.T) {
	t.Parallel()
	// 0-10 min heating to a cutoff (the anchor), idle, then 60-70 min heating again.
	base := func(i int) (bool, float64) {
		if i < 20 || (i >= 120 && i < 140) {
			return true, 1240
		}
		return true, 0
	}
	anchorEnd := hm(0, 0, 10)

	t.Run("last cycle ends with the plug switched off", func(t *testing.T) {
		st := openStore(t)
		samples := manual(monday, 240, func(i int) (bool, float64) {
			if i >= 140 {
				return false, 0
			}
			return base(i)
		})
		insert(t, st, samples)
		end := samples[len(samples)-1].At
		res, err := Evaluate(t.Context(), deps(st, nil), monday, monday.AddDate(0, 0, 1), end, nil)
		if err != nil {
			t.Fatal(err)
		}
		want := []Interval{{Start: anchorEnd, End: end}}
		if !sameIntervals(res.Gaps, want) {
			t.Errorf("gaps = %+v, want %+v (extended to the end of the data)", res.Gaps, want)
		}
		if !res.EndStateApproximate {
			t.Errorf("end state should be approximate: the draws after the last cutoff are unknown")
		}
	})

	t.Run("data hole after the last cycle", func(t *testing.T) {
		st := openStore(t)
		samples := manual(monday, 240, base)
		samples = slices.Delete(samples, 180, 200) // ten minutes without data
		insert(t, st, samples)
		end := samples[len(samples)-1].At
		res, err := Evaluate(t.Context(), deps(st, nil), monday, monday.AddDate(0, 0, 1), end, nil)
		if err != nil {
			t.Fatal(err)
		}
		want := []Interval{{Start: hm(0, 1, 10), End: end}}
		if !sameIntervals(res.Gaps, want) {
			t.Errorf("gaps = %+v, want %+v (from the last cutoff to the end of the data)", res.Gaps, want)
		}
		if got := res.Shadows[0].Gaps; !sameIntervals(got, want) {
			t.Errorf("shadow gaps = %+v, want %+v", got, want)
		}
		if !res.EndStateApproximate {
			t.Errorf("end state should be approximate after a data hole")
		}
	})

	t.Run("cycle still heating at the last sample", func(t *testing.T) {
		st := openStore(t)
		samples := manual(monday, 240, func(i int) (bool, float64) {
			if i >= 200 {
				return true, 1240 // the heater restarted at 01:40 and is still on
			}
			return base(i)
		})
		insert(t, st, samples)
		end := samples[len(samples)-1].At
		res, err := Evaluate(t.Context(), deps(st, nil), monday, monday.AddDate(0, 0, 1), end, nil)
		if err != nil {
			t.Fatal(err)
		}
		want := []Interval{{Start: hm(0, 1, 10), End: end}}
		if !sameIntervals(res.Gaps, want) {
			t.Errorf("gaps = %+v, want %+v (from the last cutoff to the end of the data)", res.Gaps, want)
		}
		if !res.EndStateApproximate {
			t.Errorf("end state should be approximate with a cycle unfinished at the end")
		}
	})

	t.Run("idle tail with regular samples is not a gap", func(t *testing.T) {
		st := openStore(t)
		insert(t, st, manual(monday, 240, base))
		res, err := Evaluate(t.Context(), deps(st, nil), monday, monday.AddDate(0, 0, 1), hm(0, 2, 0), nil)
		if err != nil {
			t.Fatal(err)
		}
		if len(res.Gaps) != 0 {
			t.Errorf("gaps = %+v, want none", res.Gaps)
		}
		// Full at the 01:10 cutoff, then about 50 minutes of losses at about 0.65 K/h.
		if res.EndStateApproximate || res.RealEndC < 89.3 || res.RealEndC > 89.6 {
			t.Errorf("real end %.3f °C (approximate %v), want about 89.47 and exact", res.RealEndC, res.EndStateApproximate)
		}
	})
}

// TestSavingsAtEqualEndState: on vacation the shadow never heats and its tank just cools, while
// the real tank is kept near the cutoff. Raw, that looks like saving all the real energy; at
// equal end state the saving is only the losses the cooler shadow tank avoided.
func TestSavingsAtEqualEndState(t *testing.T) {
	t.Parallel()
	st := openStore(t)
	insert(t, st, synth.Default(monday, monday.Add(30*time.Hour)).Samples())
	if err := st.ReplaceEvents(t.Context(), monday.Add(-time.Hour), monday.AddDate(0, 0, 3), []store.Event{
		{Title: "Vacanza", Start: monday.Add(-time.Hour), End: monday.AddDate(0, 0, 3)},
	}); err != nil {
		t.Fatal(err)
	}
	res, err := Evaluate(t.Context(), deps(st, nil), monday, monday.AddDate(0, 0, 2), time.Time{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if res.EndStateApproximate {
		t.Fatalf("end state approximate, gaps %+v; want an idle tail for this test", res.Gaps)
	}
	var sh Shadow
	for _, x := range res.Shadows {
		if x.Primary {
			sh = x
		}
	}
	if sh.KWh != 0 || sh.FinalC >= 80 {
		t.Fatalf("shadow heated %.3f kWh and ends at %.1f °C; want no heating and a cooled tank", sh.KWh, sh.FinalC)
	}
	if res.Real.KWh < 1 {
		t.Fatalf("real energy %.2f kWh, want over 1 kWh of losses in a day", res.Real.KWh)
	}

	// Review T2: the ground truth comes from the synthetic data, whose tank swings in its 3 K
	// band: the metered energy against the shadow brought to the real end temperature. The
	// baseline models the same band, so the two agree within a few watt-hours.
	c := Params(testConfig(), time.UTC).Tank.CapacityWhPerK()
	truth := res.Real.KWh - (sh.KWh + c*(res.RealEndC-sh.FinalC)/1000)
	t.Logf("baseline %.3f kWh, raw saving %.3f kWh, at equal end state %.3f kWh, ground truth %.3f kWh, model error %.3f kWh",
		res.Baseline.KWh, res.Baseline.KWh-sh.KWh, sh.SavedKWh, truth, res.Baseline.ModelErrorKWh)
	if math.Abs(sh.SavedKWh-truth) > 0.01 {
		t.Errorf("saving at equal end state %.3f kWh, want the ground truth %.3f kWh (raw saving was %.2f kWh)",
			sh.SavedKWh, truth, res.Baseline.KWh-sh.KWh)
	}
	if sh.SavedKWh <= 0 || sh.SavedKWh > 0.25*res.Baseline.KWh {
		t.Errorf("saving at equal end state %.3f kWh of %.3f, want a small positive share", sh.SavedKWh, res.Baseline.KWh)
	}
}

func TestEvaluateInlet(t *testing.T) {
	t.Parallel()
	sc := synth.Default(monday, monday.Add(12*time.Hour))
	samples := sc.Samples()
	end := samples[len(samples)-1].At
	tests := []struct {
		name        string
		outdoor     Outdoor
		want        float64
		wantWarning bool
	}{
		{"latest reading at or before now", &fakeOutdoor{points: []termometri.Point{
			{At: end.Add(-50 * time.Minute), Celsius: 9}, {At: end.Add(-20 * time.Minute), Celsius: 7.5}, {At: end.Add(time.Minute), Celsius: 30},
		}}, 7.5, false},
		{"stale reading falls back", &fakeOutdoor{points: []termometri.Point{{At: end.Add(-3 * time.Hour), Celsius: 9}}}, 5, false},
		{"no termometri falls back", nil, 5, false},
		{"read error falls back with a warning", &fakeOutdoor{err: errors.New("database is locked")}, 5, true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			st := openStore(t)
			insert(t, st, samples)
			res, err := Evaluate(t.Context(), deps(st, tc.outdoor), monday, monday.AddDate(0, 0, 1), end, nil)
			if err != nil {
				t.Fatal(err)
			}
			if res.Decision == nil || res.Decision.InletC == nil || *res.Decision.InletC != tc.want {
				t.Fatalf("decision %+v, want inlet %v", res.Decision, tc.want)
			}
			if got := len(res.Warnings) > 0; got != tc.wantWarning {
				t.Errorf("warnings %q, want some = %v", res.Warnings, tc.wantWarning)
			}
		})
	}
}

func TestEvaluateUsesOverridesAndAtHome(t *testing.T) {
	t.Parallel()
	sc := synth.Default(monday, hm(0, 12, 0))
	samples := sc.Samples()
	now := samples[len(samples)-1].At // Monday about noon, inside the day window

	t.Run("day window without overrides", func(t *testing.T) {
		st := openStore(t)
		insert(t, st, samples)
		res, err := Evaluate(t.Context(), deps(st, nil), monday, now.Add(time.Second), now, nil)
		if err != nil {
			t.Fatal(err)
		}
		if d := res.Decision; d.On || d.Need != 0 || d.NeedReason != schedule.ReasonDay {
			t.Errorf("decision %+v, want off with need 0 in the day window", d)
		}
	})

	t.Run("heat now", func(t *testing.T) {
		st := openStore(t)
		insert(t, st, samples)
		if err := st.AddOverride(t.Context(), now.Add(-10*time.Minute), now.Add(110*time.Minute), "app"); err != nil {
			t.Fatal(err)
		}
		res, err := Evaluate(t.Context(), deps(st, nil), monday, now.Add(time.Second), now, nil)
		if err != nil {
			t.Fatal(err)
		}
		if d := res.Decision; !d.On || d.Reason != policy.ReasonManual {
			t.Errorf("decision %+v, want on for the manual override", d)
		}
	})

	t.Run("at home cancels the day window", func(t *testing.T) {
		st := openStore(t)
		insert(t, st, samples)
		if err := st.SetAtHome(t.Context(), hm(0, 7, 0), true, time.Time{}); err != nil {
			t.Fatal(err)
		}
		res, err := Evaluate(t.Context(), deps(st, nil), monday, now.Add(time.Second), now, nil)
		if err != nil {
			t.Fatal(err)
		}
		if d := res.Decision; d.Need != 2 || d.NeedReason != schedule.ReasonBase {
			t.Errorf("decision %+v, want the base need of 2 while at home", d)
		}
	})
}

// TestEvaluateNonFiniteBecomesNil: on vacation nothing is required (-Inf) and with the inlet
// above the shower mix temperature the tank holds infinitely many showers (+Inf).
func TestEvaluateNonFiniteBecomesNil(t *testing.T) {
	t.Parallel()
	sc := synth.Default(monday, monday.Add(12*time.Hour))
	samples := sc.Samples()
	end := samples[len(samples)-1].At
	st := openStore(t)
	insert(t, st, samples)
	if err := st.ReplaceEvents(t.Context(), monday.Add(-time.Hour), monday.AddDate(0, 0, 3), []store.Event{
		{Title: "Vacanza al mare", Start: monday.Add(-time.Hour), End: monday.AddDate(0, 0, 3)},
	}); err != nil {
		t.Fatal(err)
	}
	outdoor := constOutdoor(monday.Add(-3*time.Hour), monday.AddDate(0, 0, 1), 40)

	res, err := Evaluate(t.Context(), deps(st, outdoor), monday, monday.AddDate(0, 0, 1), end, nil)
	if err != nil {
		t.Fatal(err)
	}
	d := res.Decision
	if d.RequiredC != nil || d.TargetC != nil || d.Showers != nil {
		t.Errorf("decision required %v target %v showers %v, want nil for non-finite values", d.RequiredC, d.TargetC, d.Showers)
	}
	if d.NeedReason != schedule.ReasonVacation {
		t.Errorf("need reason %q, want vacation", d.NeedReason)
	}
	for _, p := range res.Timeline {
		if p.RequiredC != nil {
			t.Fatalf("timeline point %+v, want no requirement on vacation", p)
		}
	}
	raw, err := json.Marshal(res)
	if err != nil {
		t.Fatalf("json.Marshal: %v", err)
	}
	if !strings.Contains(string(raw), `"required_c":null`) {
		t.Errorf("JSON should carry null for the missing requirement")
	}
}

// TestEvaluateZeroNowDecidesAtTheEnd: a replay has no meaningful wall clock; the decision is
// taken where the shadow stops.
func TestEvaluateZeroNowDecidesAtTheEnd(t *testing.T) {
	t.Parallel()
	st := openStore(t)
	samples := synth.Default(monday, monday.Add(12*time.Hour)).Samples()
	insert(t, st, samples)
	outdoor := constOutdoor(monday.Add(-3*time.Hour), monday.AddDate(0, 0, 1), 9)
	res, err := Evaluate(t.Context(), deps(st, outdoor), monday, monday.AddDate(0, 0, 1), time.Time{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if d := res.Decision; d == nil || !d.At.Equal(res.End) || d.InletC == nil || *d.InletC != 9 {
		t.Errorf("decision %+v, want it at the shadow end %v with the outdoor reading there", d, res.End)
	}
}

func TestEvaluateErrors(t *testing.T) {
	t.Parallel()
	st := openStore(t)
	if _, err := Evaluate(t.Context(), deps(st, nil), monday, monday, monday, nil); err == nil {
		t.Errorf("empty period: want an error")
	}
	if _, err := Evaluate(t.Context(), deps(st, nil), monday, monday.Add(time.Hour), monday, []float64{2}); err == nil {
		t.Errorf("invalid usable fraction: want an error")
	}
	_ = st.Close()
	if _, err := Evaluate(t.Context(), deps(st, nil), monday, monday.Add(time.Hour), monday, nil); err == nil {
		t.Errorf("closed store: want an error")
	}
}

// TestCyclesLooksBack: a draw needs the cutoff before it, which may be before `from`.
func TestCyclesLooksBack(t *testing.T) {
	t.Parallel()
	st := openStore(t)
	sc := twoDays()
	insert(t, st, sc.Samples())
	from, to := hm(0, 16, 20), hm(0, 23, 0)
	cs, err := Cycles(t.Context(), deps(st, nil), from, to)
	if err != nil {
		t.Fatal(err)
	}
	if len(cs) == 0 {
		t.Fatal("no cycles")
	}
	for _, c := range cs {
		if c.Start.Before(from) || !c.Start.Before(to) {
			t.Errorf("cycle starting at %v outside [%v, %v)", c.Start, from, to)
		}
	}
	if c := cs[0]; !near(c.Start, hm(0, 16, 23), time.Minute) || c.DrawKWh < 4 {
		t.Errorf("first cycle %+v, want the big draw near 16:23 with its estimate", c)
	}
	if cs[0].PauseBeforeMinutes <= 0 {
		t.Errorf("first cycle should know the pause before it, from the look-back")
	}
}

func TestCache(t *testing.T) {
	t.Parallel()
	var c Cache
	if _, ok := c.Get(); ok {
		t.Fatal("empty cache reports a result")
	}
	var wg sync.WaitGroup
	for i := range 8 {
		wg.Go(func() {
			c.Set(Result{Samples: i})
			_, _ = c.Get()
		})
	}
	wg.Wait()
	if _, ok := c.Get(); !ok {
		t.Fatal("cache lost its result")
	}
}

// TestGapDrawKeepsSavings (review M4): a 3-minute data hole inside the reheating after a draw
// breaks the chain of inferred draws. The heat drawn in that gap is still known from the
// metered energy up to the closing cutoff: it reaches the shadow as one draw at the gap start,
// so the hole must not turn the cost of the draw into savings.
func TestGapDrawKeepsSavings(t *testing.T) {
	t.Parallel()
	run := func(holes []schedule.Interval) (Result, Shadow) {
		st := openStore(t)
		sc := twoDays()
		sc.Draws = append(sc.Draws, cycles.Draw{At: hm(1, 19, 0), EnergyWh: 2100})
		sc.Holes = holes
		insert(t, st, sc.Samples())
		outdoor := constOutdoor(monday.Add(-3*time.Hour), monday.AddDate(0, 0, 3), 10)
		res, err := Evaluate(t.Context(), deps(st, outdoor), monday, monday.AddDate(0, 0, 2), time.Time{}, nil)
		if err != nil {
			t.Fatal(err)
		}
		for _, s := range res.Shadows {
			if s.Primary {
				return res, s
			}
		}
		t.Fatal("no primary shadow")
		return res, Shadow{}
	}
	clean, cs := run(nil)
	holed, hs := run([]schedule.Interval{{Start: hm(1, 19, 30), End: hm(1, 19, 33)}})
	t.Logf("clean: saved %.3f kWh, shadow draws %.3f kWh; holed: saved %.3f kWh, shadow draws %.3f kWh, gaps %+v",
		cs.SavedKWh, cs.DrawKWh, hs.SavedKWh, hs.DrawKWh, holed.Gaps)

	if clean.Approximate || len(clean.Gaps) != 0 {
		t.Fatalf("clean run: approximate %v, gaps %+v; want an exact comparison", clean.Approximate, clean.Gaps)
	}
	if !holed.Approximate || len(holed.Gaps) != 1 {
		t.Fatalf("holed run: approximate %v, gaps %+v; want one gap and an approximate comparison", holed.Approximate, holed.Gaps)
	}
	if d := math.Abs(hs.SavedKWh - cs.SavedKWh); d > 0.05*math.Abs(cs.SavedKWh) {
		t.Errorf("a 3-minute hole changed the saving by %.3f kWh (%.1f%%), want at most 5%%", d, 100*d/math.Abs(cs.SavedKWh))
	}
	if math.Abs(hs.DrawKWh-cs.DrawKWh) > 0.1 {
		t.Errorf("shadow draws %.3f kWh with the hole, %.3f without: the gap's draw went missing", hs.DrawKWh, cs.DrawKWh)
	}
	i := slices.IndexFunc(holed.Draws, func(d Draw) bool { return d.FromGap })
	if i < 0 || !holed.Draws[i].At.Equal(holed.Gaps[0].Start) || math.Abs(holed.Draws[i].KWh-2.1) > 0.3 {
		t.Errorf("draws %+v, want one from the gap at its start %v with about 2.1 kWh", holed.Draws, holed.Gaps[0].Start)
	}
	if slices.ContainsFunc(clean.Draws, func(d Draw) bool { return d.FromGap }) {
		t.Errorf("clean run has a draw from a gap: %+v", clean.Draws)
	}
}

func TestGapDraws(t *testing.T) {
	t.Parallel()
	h := func(hours float64) time.Time { return monday.Add(time.Duration(hours * float64(time.Hour))) }
	cut := func(start, end time.Time, wh float64) cycles.Cycle {
		return cycles.Cycle{Start: start, End: end, EnergyWh: wh, EndedByCutoff: true}
	}
	cs := []cycles.Cycle{
		cut(h(0), h(1), 900),
		{Start: h(2), End: h(2.5), EnergyWh: 400}, // plug switched off: breaks the chain
		cut(h(4), h(4.5), 800),                    // closes the gap [1, 4.5]
		cut(h(6), h(6.2), 150),                    // gap [4.5, 6.2] closed, but only losses
		{Start: h(8), End: h(8.5), EnergyWh: 600}, // trailing: no closing cutoff
	}
	gaps := []schedule.Interval{{Start: h(1), End: h(4.5)}, {Start: h(4.5), End: h(6.2)}, {Start: h(6.2), End: h(8.5)}}
	got := gapDraws(cs, gaps, 60)
	// 400 + 800 Wh metered in [1, 4.5], minus 60 W for 3.5 hours.
	want := []cycles.Draw{{At: h(1), EnergyWh: 1200 - 60*3.5, Cycle: -1}}
	if len(got) != len(want) || !got[0].At.Equal(want[0].At) || math.Abs(got[0].EnergyWh-want[0].EnergyWh) > 1e-9 || got[0].Cycle != -1 {
		t.Errorf("gapDraws = %+v, want %+v", got, want)
	}
}

// TestEvaluateStaleDecision (review M5): when the samples stop, the decision "now" must not
// reuse the shadow tank as it was at the last sample. It cools it until now with the heater
// off, warns, and marks the decision stale.
func TestEvaluateStaleDecision(t *testing.T) {
	t.Parallel()
	samples := twoDays().Samples()
	end := samples[len(samples)-1].At
	tests := []struct {
		name      string
		poll      time.Duration
		after     time.Duration
		wantStale bool
	}{
		{"six hours without samples", 30 * time.Second, 6 * time.Hour, true},
		{"within three poll intervals", 30 * time.Second, 60 * time.Second, false},
		{"just past three poll intervals", 30 * time.Second, 91 * time.Second, true},
		{"unknown poll interval uses the sample gap limit", 0, 100 * time.Second, true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			st := openStore(t)
			insert(t, st, samples)
			d := deps(st, nil)
			d.Config.Plug.PollInterval = tc.poll
			now := end.Add(tc.after)
			res, err := Evaluate(t.Context(), d, monday, now, now, nil)
			if err != nil {
				t.Fatal(err)
			}
			dec := res.Decision
			var final float64
			for _, s := range res.Shadows {
				if s.Primary {
					final = s.FinalC
				}
			}
			if dec.Stale != tc.wantStale || (len(res.Warnings) > 0) != tc.wantStale || !dec.At.Equal(now) {
				t.Fatalf("decision at %v stale %v, warnings %q; want stale %v at now", dec.At, dec.Stale, res.Warnings, tc.wantStale)
			}
			// Newton cooling toward 18 °C with 60 W lost at 90 °C: k = 60/72 W/K, C = 80*1.163 Wh/K.
			want := final
			if tc.wantStale {
				want = 18 + (final-18)*math.Exp(-(60.0/72)/(80*1.163)*tc.after.Hours())
			}
			if math.Abs(*dec.TankC-want) > 0.05 {
				t.Errorf("tank %.3f °C, want %.3f (final %.3f cooled for %v)", *dec.TankC, want, final, tc.after)
			}
		})
	}
}

// TestComparisonLiteral (review m19): the saving at equal end state on hand-computed numbers.
// Baseline: 10 kWh, tank at 85 °C at the end; capacity 93.04 Wh/K; tariff 0.30 euro/kWh.
func TestComparisonLiteral(t *testing.T) {
	t.Parallel()
	// The simulated always-on baseline: 10 kWh, ending at 85 °C.
	c := comparison{baselineKWh: 10, baselineEndC: 85, capacityWhPerK: 93.04, tariff: 0.30}
	tests := []struct {
		name                         string
		energyWh, finalC             float64
		adjusted, saved, eur, adjEUR float64
	}{
		// 4 kWh + 93.04 Wh/K * 25 K = 6.326 kWh; 10 - 6.326 = 3.674 kWh.
		{"shadow colder: charged the missing heat", 4000, 60, 6.326, 3.674, 1.2, 1.8978},
		// 4 kWh - 93.04 Wh/K * 3 K = 3.72088 kWh; 10 - 3.72088 = 6.27912 kWh.
		{"shadow warmer: credited the extra heat", 4000, 88, 3.72088, 6.27912, 1.2, 1.116264},
		{"same end state: nothing to adjust", 4000, 85, 4, 6, 1.2, 1.2},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			sh := c.shadowView(shadow.Report{EnergyWh: tc.energyWh, FinalC: tc.finalC}, 0.85, true)
			if math.Abs(sh.KWh-tc.energyWh/1000) > 1e-9 || math.Abs(sh.AdjustedKWh-tc.adjusted) > 1e-9 ||
				math.Abs(sh.SavedKWh-tc.saved) > 1e-9 || math.Abs(sh.EUR-tc.eur) > 1e-9 ||
				math.Abs(sh.AdjustedEUR-tc.adjEUR) > 1e-9 || math.Abs(sh.SavedEUR-tc.saved*0.30) > 1e-9 {
				t.Errorf("got %+v, want adjusted %v kWh, saved %v kWh, %v and %v euro", sh, tc.adjusted, tc.saved, tc.eur, tc.adjEUR)
			}
		})
	}
}

// TestEvaluateSeesEventsBeyondTheEnd (review M15): the decision at the end of the period looks a
// horizon ahead, so it must see calendar events that start after `to`.
func TestEvaluateSeesEventsBeyondTheEnd(t *testing.T) {
	t.Parallel()
	samples := twoDays().Samples() // ends Tuesday 23:59:30, inside the night window
	to := monday.AddDate(0, 0, 2)
	run := func(events []store.Event) *Decision {
		st := openStore(t)
		insert(t, st, samples)
		if len(events) > 0 {
			if err := st.ReplaceEvents(t.Context(), to, to.AddDate(0, 0, 3), events); err != nil {
				t.Fatal(err)
			}
		}
		res, err := Evaluate(t.Context(), deps(st, nil), monday, to, time.Time{}, nil)
		if err != nil {
			t.Fatal(err)
		}
		return res.Decision
	}
	if d := run(nil); d.RequiredC == nil {
		t.Fatalf("without events: required %v, want a temperature for the 06:00 need", d.RequiredC)
	}
	// Away from Wednesday 05:00: within the horizon nothing is needed any more.
	if d := run([]store.Event{{Title: "Vacanza", Start: to.Add(5 * time.Hour), End: to.AddDate(0, 0, 3)}}); d.RequiredC != nil {
		t.Errorf("with a vacation starting after the period: required %.2f °C, want none", *d.RequiredC)
	}
}

// TestEvaluateCutoffAtTheLastSample (review m17): a cutoff seen only at the last sample leaves
// nothing to simulate.
func TestEvaluateCutoffAtTheLastSample(t *testing.T) {
	t.Parallel()
	st := openStore(t)
	samples := manual(monday, 21, func(i int) (bool, float64) {
		if i < 20 {
			return true, 1240
		}
		return true, 0
	})
	insert(t, st, samples)
	res, err := Evaluate(t.Context(), deps(st, nil), monday, monday.AddDate(0, 0, 1), time.Time{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Cycles) != 1 || !res.Cycles[0].EndedByCutoff || !res.Cycles[0].End.Equal(samples[20].At) {
		t.Fatalf("cycles %+v, want one ended by cutoff at the last sample", res.Cycles)
	}
	if res.EnoughData || res.Decision != nil {
		t.Errorf("enough data %v, decision %+v; want not enough data", res.EnoughData, res.Decision)
	}
}

// TestSavingsRobustToLossMismatch (review R4): the real tank loses 54 or 73 W at the cutoff while
// the model assumes 60 W. The mismatch must show up as model error, not as savings. The stated
// bound: the model error moves by at least 40% of the loss difference at the cutoff over the
// simulated hours (the tank is not always at the cutoff, and the inference books part of the
// extra heat as draws, which the baseline and the shadows share), while the saving moves by at
// most 0.1 kWh, less than the model error moves in either case.
func TestSavingsRobustToLossMismatch(t *testing.T) {
	t.Parallel()
	run := func(lossW float64) (Result, Shadow) {
		st := openStore(t)
		sc := twoDays()
		sc.Tank.LossWAtCutoff = lossW
		insert(t, st, sc.Samples())
		outdoor := constOutdoor(monday.Add(-3*time.Hour), monday.AddDate(0, 0, 3), 10)
		res, err := Evaluate(t.Context(), deps(st, outdoor), monday, monday.AddDate(0, 0, 2), time.Time{}, nil)
		if err != nil {
			t.Fatal(err)
		}
		for _, s := range res.Shadows {
			if s.Primary {
				return res, s
			}
		}
		t.Fatal("no primary shadow")
		return res, Shadow{}
	}
	r54, s54 := run(54)
	r60, s60 := run(60)
	r73, s73 := run(73)
	for _, x := range []struct {
		w float64
		r Result
		s Shadow
	}{{54, r54, s54}, {60, r60, s60}, {73, r73, s73}} {
		t.Logf("losses %.0f W: real %.3f kWh, baseline %.3f kWh, model error %+.3f kWh, saving %.3f kWh", x.w, x.r.Real.KWh, x.r.Baseline.KWh, x.r.Baseline.ModelErrorKWh, x.s.SavedKWh)
	}

	hours := r60.End.Sub(r60.Start).Hours()
	for _, x := range []struct {
		w                  float64
		modelError, saving float64 // moves from the 60 W run, signed as the losses move
	}{
		{73, r73.Baseline.ModelErrorKWh - r60.Baseline.ModelErrorKWh, s73.SavedKWh - s60.SavedKWh},
		{54, r60.Baseline.ModelErrorKWh - r54.Baseline.ModelErrorKWh, s60.SavedKWh - s54.SavedKWh},
	} {
		if want := 0.4 * math.Abs(x.w-60) * hours / 1000; x.modelError < want {
			t.Errorf("%.0f W: model error moved by %.3f kWh, want at least %.3f", x.w, x.modelError, want)
		}
		if math.Abs(x.saving) > 0.1 || math.Abs(x.saving) >= x.modelError {
			t.Errorf("%.0f W: saving moved by %.3f kWh, want at most 0.1 and less than the model error (%.3f)", x.w, x.saving, x.modelError)
		}
	}
}

// bandScenario: two days of an always-on heater whose thermostat restarts restartK below the
// cutoff, with draws small enough that inferring them adds no visible error.
func bandScenario(restartK float64) synth.Scenario {
	sc := synth.Default(monday, monday.AddDate(0, 0, 2))
	sc.RestartK = restartK
	sc.Draws = []cycles.Draw{
		{At: hm(0, 7, 0), EnergyWh: 1500},
		{At: hm(0, 19, 30), EnergyWh: 1500},
		{At: hm(1, 7, 30), EnergyWh: 1200},
	}
	return sc
}

// TestBaselineThermostatBand (review T1): the real heater, left on, restarts only once the tank
// has cooled by its thermostat band, so it loses less than a tank held at the cutoff. The
// ground truth is the metered energy against the shadow at the real end temperature; it differs
// from the saving by the model error. With the configured band matching the data, that error is
// only the draws the inference misses (see TestEvaluateTwoDays), within 0.01 kWh. With a wrong
// band the model error moves by about the losses of half the band difference over the hours
// simulated; the test asks at least half of that, in the right direction.
func TestBaselineThermostatBand(t *testing.T) {
	t.Parallel()
	run := func(dataBandK, configBandK float64) (Result, Shadow) {
		st := openStore(t)
		insert(t, st, bandScenario(dataBandK).Samples())
		d := deps(st, constOutdoor(monday.Add(-3*time.Hour), monday.AddDate(0, 0, 3), 10))
		d.Config.Tank.ThermostatBandK = configBandK
		res, err := Evaluate(t.Context(), d, monday, monday.AddDate(0, 0, 2), time.Time{}, nil)
		if err != nil || !res.EnoughData || res.Approximate || res.EndStateApproximate {
			t.Fatalf("Evaluate: %v, %+v; want enough clean data", err, res)
		}
		for _, sh := range res.Shadows {
			if sh.Primary {
				return res, sh
			}
		}
		t.Fatal("no primary shadow")
		return res, Shadow{}
	}
	c := Params(testConfig(), time.UTC).Tank.CapacityWhPerK()
	truth := func(res Result, sh Shadow) float64 {
		return res.Real.KWh - (sh.KWh + c*(res.RealEndC-sh.FinalC)/1000)
	}

	matched, sh := run(2.5, 2.5)
	var short float64
	for i, want := range bandScenario(2.5).Draws {
		short += want.EnergyWh/1000 - matched.Draws[i].KWh
	}
	t.Logf("matched: saving %.3f kWh, ground truth %.3f kWh, draws short by %.4f kWh, model error %+.4f kWh, band %+v",
		sh.SavedKWh, truth(matched, sh), short, matched.Baseline.ModelErrorKWh, matched.ThermostatBand)
	if len(matched.Draws) != 3 || sh.SavedKWh <= 0.2 || math.Abs(truth(matched, sh)-sh.SavedKWh-short) > 0.01 {
		t.Errorf("saving %.3f kWh, want a real saving within 0.01 kWh of the ground truth %.3f less the draws' shortfall %.4f",
			sh.SavedKWh, truth(matched, sh), short)
	}
	if b := matched.ThermostatBand; b.ConfiguredK != 2.5 || b.EstimatedK == nil || math.Abs(*b.EstimatedK-2.5) > 0.1 || b.Cycles < 5 {
		t.Errorf("thermostat band %+v, want configured 2.5 K and about 2.5 K estimated from at least 5 standby cycles", b)
	}

	hours := matched.End.Sub(matched.Start).Hours()
	k := Params(testConfig(), time.UTC).Tank.LossCoeffWPerK()
	for _, configBandK := range []float64{0.5, 6} {
		res, sh := run(2.5, configBandK)
		moved := res.Baseline.ModelErrorKWh - matched.Baseline.ModelErrorKWh
		t.Logf("configured %.1f K: saving %.3f kWh, ground truth %.3f kWh, model error %+.4f kWh (moved %+.4f)",
			configBandK, sh.SavedKWh, truth(res, sh), res.Baseline.ModelErrorKWh, moved)
		// A smaller configured band keeps the simulated tank warmer: it loses more than the real
		// one, so the model error (real minus simulated) goes down, and up for a larger band.
		want := 0.5 * k * (configBandK - 2.5) / 2 * hours / 1000
		if math.Copysign(1, moved) != math.Copysign(1, want) || math.Abs(moved) < math.Abs(want) {
			t.Errorf("configured %.1f K on a 2.5 K heater: model error moved by %+.4f kWh, want at least %+.4f", configBandK, moved, want)
		}
		if b := res.ThermostatBand; b.ConfiguredK != configBandK || b.EstimatedK == nil || math.Abs(*b.EstimatedK-2.5) > 0.1 {
			t.Errorf("thermostat band %+v, want configured %.1f K and the data's 2.5 K estimated", b, configBandK)
		}
	}
}

// TestEstimateBand: only cycles that refill the standby losses after a cutoff count: each one
// put back the band plus the losses while heating. The median resists the odd cycle.
func TestEstimateBand(t *testing.T) {
	t.Parallel()
	const capacity, lossW = 100.0, 60.0
	at := func(min int) time.Time { return monday.Add(time.Duration(min) * time.Minute) }
	// A standby cycle of 10 minutes for a band of k kelvin: k*100 Wh plus 10 Wh of losses.
	standby := func(from int, k float64) cycles.Cycle {
		return cycles.Cycle{Start: at(from), End: at(from + 10), EnergyWh: k*capacity + 10, EndedByCutoff: true}
	}
	cs := []cycles.Cycle{
		standby(0, 9), // the first cycle: the tank state before it is unknown
		standby(200, 2),
		standby(400, 9), // a draw was inferred from it
		{Start: at(600), End: at(610), EnergyWh: 900, EndedByCutoff: false}, // stopped by the plug
		standby(800, 9), // after a cycle that did not end at the cutoff
		standby(1000, 3),
		{Start: at(1200), End: at(1210), EnergyWh: 210, EndedByCutoff: true, HasGap: true},
		{Start: at(1400), End: at(1410), EnergyWh: 210, EndedByCutoff: true, GapBefore: true},
		standby(1600, 2.5),
		standby(1800, 9), // inside a gap
		standby(2000, 2.75),
	}
	draws := []cycles.Draw{{At: at(398), EnergyWh: 500, Cycle: 2}}
	gaps := []schedule.Interval{{Start: at(1790), End: at(1815)}}
	b := estimateBand(cs, draws, gaps, lossW, capacity)
	if b.Cycles != 4 || b.EstimatedK == nil || math.Abs(*b.EstimatedK-2.625) > 1e-9 {
		t.Errorf("estimate %+v, want the median 2.625 K of the 4 standby cycles (2, 3, 2.5, 2.75)", b)
	}
	if b := estimateBand(cs[:1], nil, nil, lossW, capacity); b.Cycles != 0 || b.EstimatedK != nil {
		t.Errorf("estimate %+v, want none without standby cycles", b)
	}
	if b := estimateBand(cs[:3], nil, nil, lossW, capacity); b.Cycles != 2 || b.EstimatedK == nil || math.Abs(*b.EstimatedK-5.5) > 1e-9 {
		t.Errorf("estimate %+v, want the mean of an even pair (2 and 9 K: 5.5)", b)
	}
}

// TestEvaluateInRomeAcrossDST (review R3): the engine evaluates the schedule on the configured
// wall clock. On the spring night the night ends at 06:00 in Rome, which is 04:00 UTC that day
// and not 05:00 as the day before.
func TestEvaluateInRomeAcrossDST(t *testing.T) {
	t.Parallel()
	rome, err := time.LoadLocation("Europe/Rome")
	if err != nil {
		t.Fatal(err)
	}
	start, end := time.Date(2027, 3, 27, 20, 0, 0, 0, rome), time.Date(2027, 3, 28, 9, 0, 0, 0, rome)
	st := openStore(t)
	insert(t, st, synth.Default(start, end).Samples())
	d := deps(st, nil)
	d.Location = rome
	res, err := Evaluate(t.Context(), d, start, end, time.Time{}, nil)
	if err != nil || !res.EnoughData {
		t.Fatalf("Evaluate: %v, enough data %v", err, res.EnoughData)
	}
	nightEnd := time.Date(2027, 3, 28, 4, 0, 0, 0, time.UTC)
	var firstBase time.Time
	for _, p := range res.Timeline {
		if p.At.After(time.Date(2027, 3, 28, 0, 0, 0, 0, time.UTC)) && p.Need == 2 {
			firstBase = p.At
			break
		}
	}
	if firstBase.Before(nightEnd) || !firstBase.Before(nightEnd.Add(5*time.Minute)) {
		t.Errorf("two showers needed from %v (%v in Rome), want the first point at or after 06:00 CEST (%v)", firstBase.UTC(), firstBase.In(rome), nightEnd)
	}
}
