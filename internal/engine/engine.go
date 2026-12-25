// ABOUTME: Ties the stored samples, calendar, overrides and outdoor temperature to the pure model: cycles, draws, shadow runs, decision now
// ABOUTME: Maps the configuration to policy parameters and returns a JSON-friendly Result (non-finite floats become null)

// Package engine evaluates the dry run over a period. It reads the store and the termometri
// series, derives cycles and draws from the samples, runs one shadow tank per usable fraction
// from the first moment the real tank is known to be full, and takes the decision "now" from
// where the primary shadow stopped. It never talks to the plug.
package engine

import (
	"context"
	"fmt"
	"math"
	"slices"
	"sort"
	"sync"
	"time"

	"github.com/maroffo/acquacalda/internal/config"
	"github.com/maroffo/acquacalda/internal/cycles"
	"github.com/maroffo/acquacalda/internal/policy"
	"github.com/maroffo/acquacalda/internal/schedule"
	"github.com/maroffo/acquacalda/internal/shadow"
	"github.com/maroffo/acquacalda/internal/store"
	"github.com/maroffo/acquacalda/internal/tank"
	"github.com/maroffo/acquacalda/internal/termometri"
)

// Model constants of the dry run (plan decisions 22-24).
const (
	CycleThresholdW = 100              // a sample above this power is heating
	MaxSampleGap    = 90 * time.Second // longer sample intervals count only this much, and mark a gap
	MinDrawWh       = 100              // smaller inferred draws are loss noise
	DrawLead        = 2 * time.Minute  // a draw starts this long before the heater restarts
	PolicyStep      = 5 * time.Minute  // sampling of the policy horizon
	SimulationStep  = time.Minute      // step of the shadow tank

	// inletMaxAge is how old an outdoor reading may be and still stand for the inlet water,
	// the same limit termometri.Reader.OutdoorAt applies.
	inletMaxAge = 2 * time.Hour
	// cyclesLookback lets Cycles find the cutoff that anchors the first draw of the period.
	cyclesLookback = 24 * time.Hour
)

// defaultFractions are the usable fractions of the sensitivity runs, besides the configured one.
var defaultFractions = []float64{0.7, 1.0}

// Store is the part of the service store the engine reads.
type Store interface {
	Samples(ctx context.Context, from, to time.Time) ([]store.Sample, error)
	Events(ctx context.Context, from, to time.Time) ([]store.Event, error)
	AtHomeIntervals(ctx context.Context, from, to time.Time) ([]store.Interval, error)
	Changes(ctx context.Context, from, to time.Time) ([]schedule.Change, error)
	Extras(ctx context.Context, from, to time.Time) ([]schedule.Extra, error)
	Overrides(ctx context.Context, from, to time.Time) ([]store.Override, error)
}

// Outdoor is the termometri series used as inlet water temperature.
type Outdoor interface {
	OutdoorSeries(ctx context.Context, sensorID string, from, to time.Time) ([]termometri.Point, error)
}

// Deps are what an evaluation reads.
type Deps struct {
	Config   config.Config
	Store    Store
	Outdoor  Outdoor        // nil: the inlet is always Termometri.FallbackInletC
	Location *time.Location // wall clock of the schedule; nil means time.Local
}

// Result is an evaluation over [From, To). Shadow fields are empty when EnoughData is false.
type Result struct {
	Days       []Day     `json:"-"`
	From       time.Time `json:"from"`
	To         time.Time `json:"to"`
	EnoughData bool      `json:"enough_data"`
	Message    string    `json:"message,omitempty"`  // why there is not enough data
	Warnings   []string  `json:"warnings,omitempty"` // degraded inputs, such as the outdoor temperature
	Samples    int       `json:"samples"`
	DataStart  time.Time `json:"data_start,omitzero"` // first sample in the period
	DataEnd    time.Time `json:"data_end,omitzero"`   // last sample in the period
	Start      time.Time `json:"start,omitzero"`      // shadow start: end of the first cutoff cycle
	End        time.Time `json:"end,omitzero"`        // shadow end: the last sample
	// NotSimulated is the data before the shadow start (all the data without enough of it):
	// before the first cutoff the tank state, and so the draws, are unknown.
	NotSimulated Interval   `json:"not_simulated,omitzero"`
	Cycles       []Cycle    `json:"cycles"`
	Draws        []Draw     `json:"draws"`
	Gaps         []Interval `json:"gaps"` // periods in which the timing of the draws is unknown
	// Approximate is true when a gap overlaps the shadow period: the draws in it are an aggregate
	// estimate, or unknown at the end of the data, so the savings are approximate.
	Approximate bool   `json:"approximate"`
	Real        Energy `json:"real"` // metered energy over [Start, End), the check on the model
	// RealEndC is the estimated real tank temperature at End: the cutoff at the end of the last
	// cutoff-ended cycle, cooled by the model's losses since then. EndStateApproximate is true
	// when the draws after that cutoff are unknown (a gap reaches End): RealEndC, and the
	// model error that uses it, are then approximate.
	RealEndC            float64 `json:"real_end_c"`
	EndStateApproximate bool    `json:"end_state_approximate"`
	// Baseline is what the savings are measured against: the water heater left always on,
	// simulated with the same model and the same draws as the shadows.
	Baseline Baseline `json:"baseline"`
	// ThermostatBand is the band the baseline uses and the one measured in the data.
	ThermostatBand ThermostatBand `json:"thermostat_band"`
	Shadows        []Shadow       `json:"shadows"`
	Timeline       []Point        `json:"timeline"` // of the primary shadow
	Decision       *Decision      `json:"decision"`
}

// Cycle is a heating cycle with its cost and the draw inferred from it (zero when none).
type Cycle struct {
	Start              time.Time `json:"start"`
	End                time.Time `json:"end"`
	Minutes            float64   `json:"minutes"`
	KWh                float64   `json:"kwh"`
	EUR                float64   `json:"eur"`
	PauseBeforeMinutes float64   `json:"pause_before_minutes"`
	EndedByCutoff      bool      `json:"ended_by_cutoff"`
	HasGap             bool      `json:"has_gap"`
	GapBefore          bool      `json:"gap_before"`
	DrawKWh            float64   `json:"draw_kwh"`
}

// Draw is an inferred draw of hot water. FromGap marks the aggregate draw of a gap: the heat
// drawn somewhere in it, placed at its start.
type Draw struct {
	At      time.Time `json:"at"`
	KWh     float64   `json:"kwh"`
	FromGap bool      `json:"from_gap"`
}

// Interval is a half-open period [Start, End).
type Interval struct {
	Start time.Time `json:"start"`
	End   time.Time `json:"end"`
}

// Energy is an amount of electricity and its cost.
type Energy struct {
	KWh float64 `json:"kwh"`
	EUR float64 `json:"eur"`
}

// Baseline is the always-on water heater simulated with the same model and the same inferred
// draws, from the same full tank, following its own thermostat with the configured band: after
// a cutoff it heats again only once the tank has cooled by the band. Comparing the shadows with
// it, rather than with the metered energy, keeps the model's own error out of the savings.
// ModelErrorKWh shows that error: the metered energy minus the baseline's, both brought to the
// baseline's end temperature; ModelErrorPercent is its share of the baseline energy (nil when
// the baseline used none). A wrong band, or wrong losses, show up there.
type Baseline struct {
	KWh               float64  `json:"kwh"`
	EUR               float64  `json:"eur"`
	FinalC            float64  `json:"final_c"`
	ModelErrorKWh     float64  `json:"model_error_kwh"`
	ModelErrorPercent *float64 `json:"model_error_percent"`
}

// ThermostatBand is the restart band of the heater's own thermostat. ConfiguredK is the one the
// baseline uses. EstimatedK is measured in the data: the median, over the standby-only cycles,
// of the heat each put back, less the losses while heating, over the tank's heat capacity; nil
// without such cycles. A standby-only cycle ends at the cutoff, follows a cycle that ended at
// the cutoff, has no gap and gave no draw: it only refilled the losses since that cutoff.
type ThermostatBand struct {
	ConfiguredK float64  `json:"configured_k"`
	EstimatedK  *float64 `json:"estimated_k"`
	Cycles      int      `json:"cycles"` // the standby-only cycles behind EstimatedK
}

// Shadow is one shadow run with a given usable fraction. KWh is the heat the shadow heater put
// in. The shadow and the always-on baseline start full but end at different temperatures:
// AdjustedKWh adds the heat that brings the shadow tank from FinalC to the baseline's end
// temperature (it subtracts when the shadow ends warmer). Saved is the baseline energy minus
// AdjustedKWh: the saving relative to the always-on water heater simulated with the same model.
type Shadow struct {
	UsableFraction  float64      `json:"usable_fraction"`
	Primary         bool         `json:"primary"` // the configured fraction, which drives the decision
	KWh             float64      `json:"kwh"`
	EUR             float64      `json:"eur"`
	AdjustedKWh     float64      `json:"adjusted_kwh"`
	AdjustedEUR     float64      `json:"adjusted_eur"`
	SavedKWh        float64      `json:"saved_kwh"`
	SavedEUR        float64      `json:"saved_eur"`
	HeaterOnMinutes float64      `json:"heater_on_minutes"`
	DrawKWh         float64      `json:"draw_kwh"`
	ColdShowers     []ColdShower `json:"cold_showers"`
	DeficitMinutes  int          `json:"deficit_minutes"` // minutes with fewer showers than required
	FinalC          float64      `json:"final_c"`
	Gaps            []Interval   `json:"gaps"`
}

// ColdShower is a draw that found less usable heat in the shadow tank than it took.
type ColdShower struct {
	At           time.Time `json:"at"`
	DrawKWh      float64   `json:"draw_kwh"`
	AvailableKWh float64   `json:"available_kwh"`
}

// Point is the primary shadow state every 5 minutes.
type Point struct {
	At         time.Time `json:"at"`
	TankC      float64   `json:"tank_c"`
	RequiredC  *float64  `json:"required_c"` // nil when nothing is required within the horizon
	On         bool      `json:"on"`
	Need       int       `json:"need"`
	NeedReason string    `json:"-"`
}

// Decision is what the policy decides at At, from the primary shadow's final state. Stale
// means the samples stopped long before At: the shadow tank was then cooled from the last
// sample to At with the heater off, and the decision must not be stored or acted upon.
type Decision struct {
	MeterCutoff    time.Time `json:"meter_cutoff,omitzero"`
	ReportedLiters int       `json:"reported_liters,omitempty"`
	ExtraBoundary  time.Time `json:"-"` // next reservation start or expiry
	Uncertain      bool      `json:"uncertain"`
	Uncertainty    string    `json:"uncertainty,omitempty"`
	At             time.Time `json:"at"`
	On             bool      `json:"on"`
	Reason         string    `json:"reason"`
	Stale          bool      `json:"stale"`
	TankC          *float64  `json:"tank_c"`
	InletC         *float64  `json:"inlet_c"`
	Showers        *float64  `json:"showers"` // showers the shadow tank holds; nil when unbounded
	Need           int       `json:"need"`
	NeedReason     string    `json:"need_reason"`
	RequiredC      *float64  `json:"required_c"`
	TargetC        *float64  `json:"target_c"`
}

// Params maps the configuration to the policy parameters, with the schedule on loc's wall
// clock (nil means time.Local).
func Params(cfg config.Config, loc *time.Location) policy.Params {
	if loc == nil {
		loc = time.Local
	}
	s := cfg.Schedule
	timers := make([]schedule.Clock, len(s.FailsafeTimers))
	for i, c := range s.FailsafeTimers {
		timers[i] = clock(c)
	}
	return policy.Params{
		Tank: tank.Params{
			Liters:         cfg.Tank.Liters,
			HeaterW:        cfg.Tank.HeaterW,
			CutoffC:        cfg.Tank.CutoffC,
			AmbientC:       cfg.Tank.AmbientC,
			LossWAtCutoff:  cfg.Tank.LossWAtCutoff,
			UsableFraction: cfg.Tank.UsableFraction,
			ShowerLiters:   cfg.Shower.Liters,
			MixC:           cfg.Shower.MixC,
			MinUsefulC:     cfg.Shower.MinUsefulC,
		},
		Rules: schedule.Rules{
			Location:         loc,
			Night:            schedule.Window{Start: clock(s.Night.Start), End: clock(s.Night.End)},
			Day:              schedule.Window{Start: clock(s.Day.Start), End: clock(s.Day.End)},
			DayWeekdays:      slices.Clone(s.Day.Weekdays),
			BaseShowers:      cfg.Shower.BaseCount,
			VacationTitle:    cfg.Calendar.VacationTitle,
			TrainingKeywords: slices.Clone(cfg.Calendar.TrainingKeywords),
			People:           slices.Clone(cfg.Calendar.People),
		},
		HysteresisK:   s.HysteresisK,
		PreheatMargin: s.PreheatMargin,
		Horizon:       s.Horizon,
		Step:          PolicyStep,
		WeeklyCharge: policy.WeeklyCharge{
			Weekday:     s.WeeklyFullCharge.Weekday,
			Start:       clock(s.WeeklyFullCharge.Start),
			MaxDuration: s.WeeklyFullCharge.MaxDuration,
		},
		FailsafeTimers:    timers,
		FailsafeTolerance: s.FailsafeTolerance,
	}
}

func clock(c config.Clock) schedule.Clock { return schedule.Clock{Hour: c.Hour, Minute: c.Minute} }

// EnergyWh integrates the samples, which must be sorted by time: each sample's power counts
// until the next sample, for at most MaxSampleGap. This is the integration cycles.Detect uses.
func EnergyWh(samples []store.Sample) float64 {
	var wh float64
	for k := 1; k < len(samples); k++ {
		dt := samples[k].At.Sub(samples[k-1].At)
		wh += samples[k-1].PowerW * min(dt, MaxSampleGap).Hours()
	}
	return wh
}

// analysis is what the samples alone tell about [from, to). draws come from single cycles,
// gapDraws from the gaps a cutoff closes. trailing reports that the last gap reaches the end of
// the data: the draws after the last cutoff are unknown.
type analysis struct {
	samples  []store.Sample
	cycles   []cycles.Cycle
	draws    []cycles.Draw
	gapDraws []cycles.Draw
	gaps     []schedule.Interval
	trailing bool
}

func analyze(ctx context.Context, st Store, cfg config.Config, from, to time.Time) (analysis, error) {
	samples, err := st.Samples(ctx, from, to)
	if err != nil {
		return analysis{}, err
	}
	in := make([]cycles.Sample, len(samples))
	for i, x := range samples {
		in[i] = cycles.Sample{At: x.At, On: x.On, PowerW: x.PowerW}
	}
	cs := cycles.Detect(in, CycleThresholdW, MaxSampleGap)
	draws, gaps := cycles.InferDraws(cs, cfg.Tank.LossWAtCutoff, MinDrawWh, DrawLead)
	fromGaps := gapDraws(cs, gaps, cfg.Tank.LossWAtCutoff)
	gaps, trailing := trailingGap(in, cs, gaps)
	return analysis{samples: samples, cycles: cs, draws: draws, gapDraws: fromGaps, gaps: gaps, trailing: trailing}, nil
}

// gapDraws estimates the heat drawn in each gap that a cutoff closes: the tank is full at both
// ends, so it is the metered energy of the cycles in the gap minus the losses over its span.
// The timing inside the gap is unknown: the result is one draw at the gap start, the worst case
// for the shadow tank. A gap that no cutoff closes has no known total and gives no draw. The
// draws carry Cycle -1: they come from all the cycles in the gap, not from one.
func gapDraws(cs []cycles.Cycle, gaps []schedule.Interval, lossW float64) []cycles.Draw {
	var out []cycles.Draw
	for _, g := range gaps {
		var wh float64
		closed := false
		for _, c := range cs {
			if c.Start.Before(g.Start) || c.End.After(g.End) {
				continue
			}
			wh += c.EnergyWh
			closed = closed || (c.EndedByCutoff && c.End.Equal(g.End))
		}
		if !closed {
			continue
		}
		if wh -= lossW * g.End.Sub(g.Start).Hours(); wh > 0 && wh >= MinDrawWh {
			out = append(out, cycles.Draw{At: g.Start, EnergyWh: wh, Cycle: -1})
		}
	}
	return out
}

// trailingGap makes the draws after the last cutoff visible as a gap up to the end of the data
// when they are unknown: a chain left broken by the last cycle (InferDraws ends that gap at the
// cycle's End), a heating run still open at the last sample (Detect drops it), or a data hole.
// An idle tail with regular samples is no gap: a draw there would have restarted the heater.
func trailingGap(samples []cycles.Sample, cs []cycles.Cycle, gaps []schedule.Interval) ([]schedule.Interval, bool) {
	if len(cs) == 0 {
		return gaps, false
	}
	dataEnd := samples[len(samples)-1].At
	last := cs[len(cs)-1]
	if !last.EndedByCutoff {
		if n := len(gaps); n > 0 && gaps[n-1].End.Equal(last.End) {
			gaps[n-1].End = dataEnd
			return gaps, true
		}
		return gaps, false // no cutoff yet: nothing is known, the caller reports it
	}
	if samples[len(samples)-1].PowerW > CycleThresholdW {
		return append(gaps, schedule.Interval{Start: last.End, End: dataEnd}), true
	}
	i, _ := slices.BinarySearchFunc(samples, last.End, func(x cycles.Sample, t time.Time) int { return x.At.Compare(t) })
	for k := i + 1; k < len(samples); k++ {
		if samples[k].At.Sub(samples[k-1].At) > MaxSampleGap {
			return append(gaps, schedule.Interval{Start: last.End, End: dataEnd}), true
		}
	}
	return gaps, false
}

// Cycles returns the cycles starting in [from, to), with their inferred draws. It reads a day
// before from, so that the first cycles find the cutoff that anchors their draws.
func Cycles(ctx context.Context, d Deps, from, to time.Time) ([]Cycle, error) {
	if !to.After(from) {
		return nil, fmt.Errorf("engine: empty period [%v, %v)", from, to)
	}
	a, err := analyze(ctx, d.Store, d.Config, from.Add(-cyclesLookback), to)
	if err != nil {
		return nil, fmt.Errorf("engine: cycles: %w", err)
	}
	out := []Cycle{}
	for _, c := range cycleViews(a, d.Config.TariffEURPerKWh) {
		if !c.Start.Before(from) {
			out = append(out, c)
		}
	}
	return out, nil
}

func cycleViews(a analysis, tariff float64) []Cycle {
	drawWh := make([]float64, len(a.cycles))
	for _, d := range a.draws {
		drawWh[d.Cycle] = d.EnergyWh
	}
	out := make([]Cycle, len(a.cycles))
	for i, c := range a.cycles {
		kwh := c.EnergyWh / 1000
		out[i] = Cycle{
			Start:              c.Start,
			End:                c.End,
			Minutes:            c.End.Sub(c.Start).Minutes(),
			KWh:                kwh,
			EUR:                kwh * tariff,
			PauseBeforeMinutes: c.PauseBefore.Minutes(),
			EndedByCutoff:      c.EndedByCutoff,
			HasGap:             c.HasGap,
			GapBefore:          c.GapBefore,
			DrawKWh:            drawWh[i] / 1000,
		}
	}
	return out
}

// Evaluate runs the dry run over [from, to) and decides at now; a zero now decides at the end
// of the shadow period, which is what a replay of past data wants. etas are the usable fractions
// to simulate; empty means 0.7, the configured one and 1.0. The configured fraction is always
// simulated and is the primary run. Without a cycle ended by the thermostat cutoff there is no
// known tank state to start from: the Result then says so, with no error.
func Evaluate(ctx context.Context, d Deps, from, to, now time.Time, etas []float64) (Result, error) {
	return evaluate(ctx, d, from, to, now, etas, false)
}

func evaluate(ctx context.Context, d Deps, from, to, now time.Time, etas []float64, daily bool) (Result, error) {
	if !to.After(from) {
		return Result{}, fmt.Errorf("engine: empty period [%v, %v)", from, to)
	}
	cfg := d.Config
	fracs, err := fractions(etas, cfg.Tank.UsableFraction)
	if err != nil {
		return Result{}, err
	}
	a, err := analyze(ctx, d.Store, cfg, from, to)
	if err != nil {
		return Result{}, fmt.Errorf("engine: %w", err)
	}
	tariff := cfg.TariffEURPerKWh
	res := Result{
		From: from, To: to,
		Samples: len(a.samples),
		Cycles:  cycleViews(a, tariff),
		Draws:   []Draw{}, Gaps: []Interval{}, Shadows: []Shadow{}, Timeline: []Point{},
	}
	if daily {
		res.Days = meterDays(a.samples, from, to, Params(cfg, d.Location).Rules.Loc(), tariff)
	}
	if len(a.samples) > 0 {
		res.DataStart, res.DataEnd = a.samples[0].At, a.samples[len(a.samples)-1].At
		res.NotSimulated = Interval{Start: res.DataStart, End: res.DataEnd}
	}
	first := slices.IndexFunc(a.cycles, func(c cycles.Cycle) bool { return c.EndedByCutoff })
	if first < 0 || !res.DataEnd.After(a.cycles[first].End) {
		res.Message = "dati insufficienti: nessun ciclo terminato con lo stacco del termostato prima della fine dei dati"
		return res, nil
	}
	res.EnoughData = true
	start, end := a.cycles[first].End, res.DataEnd
	res.Start, res.End = start, end
	res.NotSimulated.End = start
	if now.IsZero() {
		now = end
	}
	for _, dr := range a.draws {
		res.Draws = append(res.Draws, Draw{At: dr.At, KWh: dr.EnergyWh / 1000})
	}
	for _, dr := range a.gapDraws {
		res.Draws = append(res.Draws, Draw{At: dr.At, KWh: dr.EnergyWh / 1000, FromGap: true})
	}
	slices.SortStableFunc(res.Draws, func(x, y Draw) int { return x.At.Compare(y.At) })
	shadowDraws := append(slices.Clone(a.draws), a.gapDraws...)
	res.Gaps = intervals(a.gaps)
	res.Approximate = slices.ContainsFunc(a.gaps, func(g schedule.Interval) bool { return g.Start.Before(end) && g.End.After(start) })

	inlet, warning := d.inlet(ctx, start.Add(-inletMaxAge), later(end, now).Add(time.Nanosecond))
	if warning != "" {
		res.Warnings = append(res.Warnings, warning)
	}
	staleAfter := 3 * cfg.Plug.PollInterval
	if staleAfter <= 0 {
		staleAfter = MaxSampleGap
	}
	stale := now.Sub(end) > staleAfter
	if stale {
		res.Warnings = append(res.Warnings, fmt.Sprintf(
			"nessun campione della presa da %d minuti: la decisione di adesso usa il serbatoio ombra lasciato raffreddare senza resistenza fino ad adesso",
			int(now.Sub(end).Minutes())))
	}
	horizonEnd := later(to, now).Add(cfg.Schedule.Horizon)
	sched, manual, err := d.inputs(ctx, start, horizonEnd)
	if err != nil {
		return Result{}, err
	}

	i0, _ := slices.BinarySearchFunc(a.samples, start, func(x store.Sample, t time.Time) int { return x.At.Compare(t) })
	realKWh := EnergyWh(a.samples[i0:]) / 1000
	res.Real = Energy{KWh: realKWh, EUR: realKWh * tariff}

	base := Params(cfg, d.Location)
	lastCutoff := start
	for _, c := range a.cycles[first:] {
		if c.EndedByCutoff {
			lastCutoff = c.End
		}
	}
	res.RealEndC = cool(base.Tank, cfg.Tank.CutoffC, lastCutoff, end)
	res.EndStateApproximate = a.trailing

	alwaysOn := shadow.Simulate(base, shadow.Inputs{
		Start: start, End: end, Step: SimulationStep, InitialC: cfg.Tank.CutoffC,
		Draws: shadowDraws, Inlet: inlet, Schedule: sched, Manual: manual,
		AlwaysOn: true, ThermostatBandK: cfg.Tank.ThermostatBandK,
	})
	capacity := base.Tank.CapacityWhPerK()
	res.ThermostatBand = estimateBand(a.cycles, a.draws, a.gaps, cfg.Tank.LossWAtCutoff, capacity)
	res.ThermostatBand.ConfiguredK = cfg.Tank.ThermostatBandK
	baselineKWh := alwaysOn.EnergyWh / 1000
	modelError := realKWh + capacity*(alwaysOn.FinalC-res.RealEndC)/1000 - baselineKWh
	res.Baseline = Baseline{
		KWh: baselineKWh, EUR: baselineKWh * tariff, FinalC: alwaysOn.FinalC,
		ModelErrorKWh: modelError, ModelErrorPercent: finite(100 * modelError / baselineKWh),
	}
	cmp := comparison{baselineKWh: baselineKWh, baselineEndC: alwaysOn.FinalC, capacityWhPerK: capacity, tariff: tariff}
	for _, eta := range fracs {
		p := base
		p.Tank.UsableFraction = eta
		rep := shadow.Simulate(p, shadow.Inputs{
			Start: start, End: end, Step: SimulationStep, InitialC: cfg.Tank.CutoffC,
			Draws: shadowDraws, Inlet: inlet, Schedule: sched, Manual: manual, Gaps: a.gaps,
		})
		primary := eta == cfg.Tank.UsableFraction
		res.Shadows = append(res.Shadows, cmp.shadowView(rep, eta, primary))
		if primary {
			if daily {
				compareDays(res.Days, alwaysOn.Days, rep.Days, capacity, tariff)
			}
			res.Timeline = timeline(rep.Timeline)
			res.Decision = decide(p, rep, now, end, stale, inlet, manual, sched)
		}
	}
	return res, nil
}

// estimateBand measures the thermostat band on the standby-only cycles (see ThermostatBand);
// ConfiguredK is left to the caller.
func estimateBand(cs []cycles.Cycle, draws []cycles.Draw, gaps []schedule.Interval, lossW, capacityWhPerK float64) ThermostatBand {
	drew := make(map[int]bool, len(draws))
	for _, d := range draws {
		drew[d.Cycle] = true
	}
	var bands []float64
	for i := 1; i < len(cs); i++ {
		c := cs[i]
		if !c.EndedByCutoff || c.HasGap || c.GapBefore || !cs[i-1].EndedByCutoff || drew[i] {
			continue
		}
		if slices.ContainsFunc(gaps, func(g schedule.Interval) bool { return g.Start.Before(c.End) && g.End.After(c.Start) }) {
			continue
		}
		bands = append(bands, (c.EnergyWh-lossW*c.End.Sub(c.Start).Hours())/capacityWhPerK)
	}
	b := ThermostatBand{Cycles: len(bands)}
	if n := len(bands); n > 0 {
		slices.Sort(bands)
		median := (bands[(n-1)/2] + bands[n/2]) / 2
		b.EstimatedK = &median
	}
	return b
}

// inlet returns the inlet temperature at any instant from the outdoor series in [from, to):
// the latest reading at or before the instant, if at most inletMaxAge old, else the fallback.
// A read error degrades to the fallback and returns a warning.
func (d Deps) inlet(ctx context.Context, from, to time.Time) (func(time.Time) float64, string) {
	fallback := d.Config.Termometri.FallbackInletC
	if d.Outdoor == nil {
		return func(time.Time) float64 { return fallback }, ""
	}
	points, err := d.Outdoor.OutdoorSeries(ctx, d.Config.Termometri.OutdoorSensorID, from, to)
	if err != nil {
		return func(time.Time) float64 { return fallback },
			fmt.Sprintf("temperatura esterna non disponibile, uso %g °C: %v", fallback, err)
	}
	return func(t time.Time) float64 {
		i := sort.Search(len(points), func(i int) bool { return points[i].At.After(t) })
		if i == 0 || t.Sub(points[i-1].At) > inletMaxAge {
			return fallback
		}
		return points[i-1].Celsius
	}, ""
}

// inputs reads the calendar, the at-home switch and the manual overrides over [from, to).
func (d Deps) inputs(ctx context.Context, from, to time.Time) (schedule.Inputs, []schedule.Interval, error) {
	events, err := d.Store.Events(ctx, from, to)
	if err != nil {
		return schedule.Inputs{}, nil, fmt.Errorf("engine: %w", err)
	}
	atHome, err := d.Store.AtHomeIntervals(ctx, from, to)
	if err != nil {
		return schedule.Inputs{}, nil, fmt.Errorf("engine: %w", err)
	}
	overrides, err := d.Store.Overrides(ctx, from, to)
	if err != nil {
		return schedule.Inputs{}, nil, fmt.Errorf("engine: %w", err)
	}
	extras, err := d.Store.Extras(ctx, from, to)
	if err != nil {
		return schedule.Inputs{}, nil, fmt.Errorf("engine: %w", err)
	}
	changes, err := d.Store.Changes(ctx, from, to)
	if err != nil {
		return schedule.Inputs{}, nil, fmt.Errorf("engine: %w", err)
	}
	in := schedule.Inputs{
		Changes: changes,
		Extras:  extras,
		Events:  make([]schedule.Event, len(events)),
		AtHome:  make([]schedule.Interval, len(atHome)),
	}
	for i, e := range events {
		in.Events[i] = schedule.Event{Title: e.Title, Start: e.Start, End: e.End}
	}
	for i, iv := range atHome {
		in.AtHome[i] = schedule.Interval{Start: iv.Start, End: iv.End}
	}
	manual := make([]schedule.Interval, len(overrides))
	for i, o := range overrides {
		manual[i] = schedule.Interval{Start: o.Start, End: o.End}
	}
	return in, manual, nil
}

// decide takes the decision at now from the shadow state at end. When stale, the shadow tank is
// first cooled from end to now with the heater off.
func decide(p policy.Params, rep shadow.Report, now, end time.Time, stale bool, inlet func(time.Time) float64,
	manual []schedule.Interval, sched schedule.Inputs) *Decision {
	inletC := inlet(now)
	tankC, commanded := rep.FinalC, rep.FinalOn
	if stale {
		tankC, commanded = cool(p.Tank, rep.FinalC, end, now), false
	}
	var manualUntil time.Time
	for _, iv := range manual {
		if iv.Contains(now) && iv.End.After(manualUntil) {
			manualUntil = iv.End
		}
	}
	dec := policy.Decide(p, policy.State{
		Now: now, TankC: tankC, InletC: inletC,
		HeaterCommanded: commanded,
		ManualUntil:     manualUntil,
		LastCutoff:      rep.LastCutoff,
		Inputs:          sched,
	})
	return &Decision{
		At:         now,
		On:         dec.On,
		Reason:     dec.Reason,
		Stale:      stale,
		TankC:      finite(tankC),
		InletC:     finite(inletC),
		Showers:    finite(p.Tank.Showers(tankC, inletC)),
		Need:       dec.Need.Showers,
		NeedReason: dec.Need.Reason,
		RequiredC:  finite(dec.RequiredC),
		TargetC:    finite(dec.TargetC),
	}
}

// comparison holds what every shadow run is compared with: the always-on baseline's energy and
// end temperature.
type comparison struct {
	baselineKWh, baselineEndC, capacityWhPerK, tariff float64
}

func (c comparison) shadowView(rep shadow.Report, eta float64, primary bool) Shadow {
	kwh := rep.EnergyWh / 1000
	adjusted := kwh + c.capacityWhPerK*(c.baselineEndC-rep.FinalC)/1000
	cold := make([]ColdShower, len(rep.ColdShowers))
	for i, cs := range rep.ColdShowers {
		cold[i] = ColdShower{At: cs.At, DrawKWh: cs.DrawWh / 1000, AvailableKWh: cs.AvailableWh / 1000}
	}
	return Shadow{
		UsableFraction:  eta,
		Primary:         primary,
		KWh:             kwh,
		EUR:             kwh * c.tariff,
		AdjustedKWh:     adjusted,
		AdjustedEUR:     adjusted * c.tariff,
		SavedKWh:        c.baselineKWh - adjusted,
		SavedEUR:        (c.baselineKWh - adjusted) * c.tariff,
		HeaterOnMinutes: rep.HeaterOn.Minutes(),
		DrawKWh:         rep.DrawWh / 1000,
		ColdShowers:     cold,
		DeficitMinutes:  rep.DeficitMinutes,
		FinalC:          rep.FinalC,
		Gaps:            intervals(rep.Gaps),
	}
}

// cool is the temperature of a tank at tempC at from, left with the heater off until to.
func cool(tk tank.Params, tempC float64, from, to time.Time) float64 {
	for t := from; t.Before(to); t = t.Add(SimulationStep) {
		tempC = tk.Step(tempC, 0, min(SimulationStep, to.Sub(t)))
	}
	return tempC
}

func timeline(points []shadow.Point) []Point {
	out := make([]Point, len(points))
	for i, p := range points {
		out[i] = Point{At: p.At, TankC: p.TankC, RequiredC: finite(p.RequiredC), On: p.On, Need: p.Need, NeedReason: p.NeedReason}
	}
	return out
}

func intervals(ivs []schedule.Interval) []Interval {
	out := make([]Interval, len(ivs))
	for i, iv := range ivs {
		out[i] = Interval{Start: iv.Start, End: iv.End}
	}
	return out
}

// fractions is the sorted, duplicate-free list of usable fractions to simulate, always
// including the configured one. Each must be in (0, 1].
func fractions(requested []float64, configured float64) ([]float64, error) {
	list := requested
	if len(list) == 0 {
		list = defaultFractions
	}
	out := append(slices.Clone(list), configured)
	for _, f := range out {
		if !(f > 0 && f <= 1) {
			return nil, fmt.Errorf("engine: usable fraction %v, want above 0 and at most 1", f)
		}
	}
	slices.Sort(out)
	return slices.Compact(out), nil
}

// finite returns a pointer to x, or nil when x is infinite or NaN (encoding/json rejects them).
func finite(x float64) *float64 {
	if math.IsInf(x, 0) || math.IsNaN(x) {
		return nil
	}
	return &x
}

func later(a, b time.Time) time.Time {
	if a.After(b) {
		return a
	}
	return b
}

// Cache keeps the current decision independent from the retrospective report.
type Cache struct {
	current *Decision
	mu      sync.RWMutex
	res     Result
	ok      bool
}

// Set replaces the cached result.
func (c *Cache) Set(r Result) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.res, c.ok = r, true
}

// Get returns the cached result; ok is false before the first Set.
func (c *Cache) Get() (r Result, ok bool) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.res, c.ok
}

// SetCurrent publishes an immutable decision or clears it if evaluation failed.
func (c *Cache) SetCurrent(dec *Decision) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.current = dec
}

// Current never falls back to a decision reconstructed from history.
func (c *Cache) Current() *Decision {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.current
}
