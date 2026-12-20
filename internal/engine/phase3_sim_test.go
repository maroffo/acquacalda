// ABOUTME: Feeds a virtual relay's power readings back into the current estimator.
// ABOUTME: Only the simulated tank and the ideal reference sensor see the hidden draws.

package engine

import (
	"slices"
	"testing"
	"time"

	"github.com/maroffo/acquacalda/internal/policy"
	"github.com/maroffo/acquacalda/internal/store"
)

type trialMode string

const (
	followShadow   trialMode = "shadow"
	heatIfUnknown  trialMode = "cautious"
	idealProbe     trialMode = "ideal"
	thermostatOnly trialMode = "thermostat"
)

type trialOptions struct {
	meterOnly                  bool
	downFrom, downUntil, timer time.Duration
	bias, secondWh             float64
}

type trialResult struct {
	staleChecks     int
	resume          *Decision
	mode            trialMode
	readings        sampleTrace
	short, unknown  time.Duration
	ready, estimate float64
	wh, adjusted    float64
	changes, cold   int
}

// Start all trials at the same observed cutoff. A decision only affects the
// next sample. The current estimator sees no samples from the future.
func runTrial(t *testing.T, mode trialMode, drawWh float64) trialResult {
	t.Helper()
	return trialOptions{}.run(t, mode, drawWh)
}

func (opts trialOptions) run(t *testing.T, mode trialMode, drawWh float64) trialResult {
	t.Helper()
	r := newLiveReplay(t, liveTrace(0), 0.85)
	anchor := r.full.Start
	samples := slices.Clone(r.samples[:r.samples.index(anchor)+1])
	cfg := r.deps.Config
	p := Params(cfg, time.UTC)
	tk, inlet := p.Tank, cfg.Termometri.FallbackInletC
	dt := cfg.Plug.PollInterval
	temp, enabled, calling := tk.CutoffC, true, false
	lastCutoff := anchor
	var state store.Estimate
	var decision *Decision
	result := trialResult{mode: mode}
	for elapsed := time.Duration(0); elapsed < 6*time.Hour; elapsed += dt {
		at := anchor.Add(elapsed)
		down := elapsed >= opts.downFrom && elapsed < opts.downUntil
		restart := elapsed > 0 && elapsed == opts.downUntil
		if opts.timer > 0 && elapsed == opts.timer {
			enabled = true
		}
		var wh float64
		switch elapsed {
		case time.Hour:
			wh = drawWh
		case 2 * time.Hour:
			wh = opts.secondWh
		}
		if wh > 0 {
			if wh > tk.UsableWh(temp, inlet) {
				result.cold++
			}
			temp = tk.Draw(temp, wh, inlet)
		}
		calling = calling || temp <= tk.CutoffC-cfg.Tank.ThermostatBandK
		x := store.Sample{At: at, On: enabled}
		if enabled && calling {
			x.PowerW = tk.HeaterW
		}
		prev := samples[len(samples)-1]
		if elapsed > 0 && !down {
			samples = append(samples, x)
		}
		result.readings = append(result.readings, x)
		changed := !down && (x.On != prev.On || x.PowerW != prev.PowerW)
		if (!down || opts.meterOnly) && (restart || changed || elapsed%PolicyStep == 0) {
			switch mode {
			case followShadow, heatIfUnknown:
				r.deps.Store = samples
				prior := state
				decision, state = r.current(at, prior)
				if restart {
					result.resume = decision
				}
				if decision.Stale {
					if !down || state != prior {
						t.Fatal("unexpected expiry or stale checkpoint update")
					}
					result.staleChecks++
					break
				}
				enabled = decision.On || (mode == heatIfUnknown && decision.Uncertain)
			case idealProbe:
				enabled = policy.Decide(p, policy.State{
					Now: at, TankC: temp + opts.bias, InletC: inlet, LastCutoff: lastCutoff, HeaterCommanded: enabled,
				}).On
			case thermostatOnly:
				enabled = true
			}
			if enabled != x.On {
				result.changes++
			}
		}
		if down || (decision != nil && decision.Uncertain) {
			result.unknown += dt
		}
		if tk.Showers(temp, inlet) < float64(p.Rules.BaseShowers) {
			result.short += dt
		}
		heat := tk.HeatWh(temp, x.PowerW, dt)
		if heat < x.PowerW*dt.Hours() {
			calling = false
			lastCutoff = at.Add(dt)
		}
		result.wh += heat
		temp = tk.Step(temp, x.PowerW, dt)
	}
	if decision != nil {
		result.estimate = *decision.Showers
	}
	result.ready = tk.Showers(temp, inlet)
	result.adjusted = result.wh + (tk.CutoffC-temp)*tk.CapacityWhPerK()
	return result
}
