// ABOUTME: Advances the running dry-run tank using only decisions already issued.
// ABOUTME: Charges confirmed draws once at cutoff and distinguishes uncertain from stale input.

package engine

import (
	"context"
	"fmt"
	"time"

	"github.com/maroffo/acquacalda/internal/config"
	"github.com/maroffo/acquacalda/internal/policy"
	"github.com/maroffo/acquacalda/internal/shadow"
	"github.com/maroffo/acquacalda/internal/store"
	"github.com/maroffo/acquacalda/internal/tank"
)

// Current advances the saved tank without running a retrospective simulation.
// The caller commits the returned state only alongside a fresh decision.
func Current(ctx context.Context, d Deps, from, now time.Time, prior store.Estimate, period time.Duration) (*Decision, store.Estimate, error) {
	// Check freshness at the collector's precision even though the persisted
	// thermal state advances in whole seconds.
	observed := now
	now = now.Truncate(time.Second)
	if prior.At.After(now) {
		return nil, prior, fmt.Errorf("engine: decision clock moved backwards")
	}
	// Include the heating sample before the anchor so Detect sees its cutoff.
	resume := !prior.At.IsZero() && !prior.At.Before(from)
	if resume {
		from = prior.MeterCutoff.Add(-MaxSampleGap)
	}
	a, err := analyze(ctx, d.Store, d.Config, from, now.Add(time.Second))
	if err != nil {
		return nil, prior, err
	}
	if len(a.samples) == 0 {
		return nil, prior, nil
	}
	last := a.samples[len(a.samples)-1]
	p := Params(d.Config, d.Location)
	state := prior
	if !resume {
		// First launch or a checkpoint older than the available history. The
		// physical tank was full at the latest observed cutoff. Start there once.
		var anchor time.Time
		for _, c := range a.cycles {
			if c.EndedByCutoff {
				anchor = c.End
			}
		}
		if anchor.IsZero() {
			return nil, prior, nil
		}
		state = store.Estimate{At: anchor, TankC: p.Tank.CutoffC, LastCutoff: anchor, MeterCutoff: anchor}
	}
	inlet, _ := d.inlet(ctx, state.At.Add(-inletMaxAge), now.Add(time.Second))
	sched, manual, err := d.inputs(ctx, now.AddDate(0, 0, -1), now.Add(d.Config.Schedule.Horizon+time.Second))
	if err != nil {
		return nil, prior, err
	}
	staleAfter := 3 * d.Config.Plug.PollInterval
	if staleAfter <= 0 {
		staleAfter = MaxSampleGap
	}
	stale := observed.Sub(last.At) > staleAfter
	until := state.At.Add(period)
	// Do not extend an outstanding heating decision across a sampling outage.
	for i := 1; i < len(a.samples); i++ {
		before, after := a.samples[i-1].At, a.samples[i].At
		if after.After(state.At) && after.Sub(before) > min(staleAfter, MaxSampleGap) && before.Before(until) {
			until = before
		}
	}
	if stale && last.At.Before(until) {
		until = last.At
	}
	if d.Config.Mode == config.ModeLive {
		advanceMetered(&state, p.Tank, a, now)
	} else {
		// A draw belongs to the cutoff that confirmed it. The timestamp inferred
		// for the historical report may precede several already-issued decisions.
		draws := make(map[int]float64)
		for _, dr := range a.draws {
			draws[dr.Cycle] = dr.EnergyWh
		}
		gaps := make(map[int64]float64)
		for _, dr := range a.gapDraws {
			gaps[dr.At.Unix()] = dr.EnergyWh
		}
		for i, c := range a.cycles {
			if !c.EndedByCutoff || !c.End.After(state.MeterCutoff) {
				continue
			}
			advance(&state, p.Tank, c.End, until)
			wh := draws[i] + gaps[state.MeterCutoff.Unix()]
			// Replace the provisional debit with the estimate from this closed
			// interval, keeping the heat actually simulated during recovery.
			if wh >= state.AppliedWh {
				state.TankC = p.Tank.Draw(state.TankC, wh-state.AppliedWh, inlet(c.End))
			} else {
				state.TankC = min(p.Tank.CutoffC, state.TankC+(state.AppliedWh-wh)/p.Tank.CapacityWhPerK())
			}
			state.ReportedLiters, state.AppliedLiters, state.AppliedWh = 0, 0, 0
			state.MeterCutoff = c.End
		}
		advance(&state, p.Tank, now, until)
	}
	// Process cutoffs first. If one closed before a report was applied,
	// the physical estimate already covers the entire interval.
	if liters := state.ReportedLiters - state.AppliedLiters; liters > 0 {
		wh := p.Tank.ShowerWh(inlet(now)) * float64(liters) / p.Tank.ShowerLiters
		before := state.TankC
		state.TankC = p.Tank.Draw(before, wh, inlet(now))
		state.AppliedWh += (before - state.TankC) * p.Tank.CapacityWhPerK()
		state.AppliedLiters = state.ReportedLiters
	}
	rep := shadow.Report{FinalC: state.TankC, FinalOn: state.On && !now.After(until), LastCutoff: state.LastCutoff}
	dec := decide(p, rep, now, now, stale, inlet, manual, sched)
	dec.MeterCutoff, dec.ReportedLiters = state.MeterCutoff, state.AppliedLiters
	dec.ExtraBoundary = sched.NextBoundary(now)
	dec.Uncertainty = uncertainty(a, state.MeterCutoff)
	dec.Uncertain = dec.Uncertainty != ""
	if dec.Uncertain && dec.Reason == policy.ReasonReady {
		dec.Reason = "stima incerta"
	}
	if stale {
		return dec, prior, nil
	}
	state.On = dec.On
	state.Uncertainty = dec.Uncertainty
	return dec, state, nil
}

// advance applies a command up to its expiry, then only standing losses.
// A physical cutoff never resets the simulated temperature.
func advance(s *store.Estimate, tk tank.Params, end, until time.Time) float64 {
	var wh float64
	for s.At.Before(end) {
		dt := min(SimulationStep, end.Sub(s.At))
		power := 0.0
		if s.On && s.At.Before(until) {
			dt = min(dt, until.Sub(s.At))
			power = tk.HeaterW
			heat := tk.HeatWh(s.TankC, power, dt)
			wh += heat
			if heat < power*dt.Hours() {
				s.LastCutoff = s.At.Add(dt)
			}
		}
		s.TankC = tk.Step(s.TankC, power, dt)
		s.At = s.At.Add(dt)
	}
	return wh
}

// An idle reading after the relay was off cannot rule out a hidden draw.
// Wait for a new cutoff before treating the reserve as settled again.
func uncertainty(a analysis, anchor time.Time) string {
	last := a.samples[len(a.samples)-1]
	switch {
	case !last.On:
		return "off"
	case last.PowerW > CycleThresholdW:
		return "heating"
	case a.trailing:
		return "gap"
	}
	for _, s := range a.samples {
		if s.At.After(anchor) && !s.On {
			return "gap"
		}
	}
	return ""
}

// advanceMetered uses only observed heating. A physical cutoff anchors the live
// estimate and settles all preceding draws, including provisional reports.
func advanceMetered(state *store.Estimate, tk tank.Params, a analysis, now time.Time) {
	for _, c := range a.cycles {
		if c.EndedByCutoff && c.End.After(state.MeterCutoff) && !c.End.Before(state.At) {
			state.At, state.MeterCutoff, state.LastCutoff = c.End, c.End, c.End
			state.TankC = tk.CutoffC
			state.AppliedLiters, state.ReportedLiters, state.AppliedWh = 0, 0, 0
		}
	}
	for i, sample := range a.samples {
		end := now
		if i+1 < len(a.samples) {
			end = a.samples[i+1].At
		}
		if !end.After(state.At) {
			continue
		}
		if state.At.Before(sample.At) {
			advance(state, tk, sample.At, time.Time{})
		}
		if sample.On && sample.PowerW > CycleThresholdW {
			until := sample.At.Add(MaxSampleGap)
			if end.Before(until) {
				until = end
			}
			if until.After(state.At) {
				state.TankC = tk.Step(state.TankC, sample.PowerW, until.Sub(state.At))
				state.At = until
			}
		}
		advance(state, tk, end, time.Time{})
	}
}
