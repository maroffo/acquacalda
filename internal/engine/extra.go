// ABOUTME: Projects an extra shower request with the same dry-run policy and tank model.
// ABOUTME: Compares two no-draw forecasts through expiry to estimate the incremental cost.

package engine

import (
	"context"
	"math"
	"time"

	"github.com/maroffo/acquacalda/internal/policy"
	"github.com/maroffo/acquacalda/internal/schedule"
	"github.com/maroffo/acquacalda/internal/shadow"
	"github.com/maroffo/acquacalda/internal/store"
)

type ExtraPlan struct {
	schedule.Extra
	Total          int        `json:"total"`
	ReadyAt        *time.Time `json:"ready_at"`
	HeatingMinutes int        `json:"heating_minutes"`
	ExtraEUR       float64    `json:"extra_eur"`
	Issue          string     `json:"issue,omitempty"`
}

// PlanExtra fixes the target at the ordinary floor for the requested instant
// plus count. A change to a higher ordinary requirement still takes precedence.
func PlanExtra(ctx context.Context, d Deps, now, start time.Time, count int, dec *Decision, saved store.Estimate) (ExtraPlan, error) {
	x := ExtraPlan{Extra: schedule.Extra{Created: now, Start: start, End: start.Add(2 * time.Hour), Count: count}}
	p := Params(d.Config, d.Location)
	in, manual, err := d.inputs(ctx, now.AddDate(0, 0, -1), x.End.Add(p.Horizon+time.Second))
	if err != nil {
		return x, err
	}
	x.Target = p.Rules.Floor(start, in).Showers + count
	in.Extras = []schedule.Extra{x.Extra}
	x.Total = p.Rules.Planned(start, now, in).Showers
	saved, inlet, issue := projectionStart(p, in, now, start, x.End, dec, saved)
	if issue != "" {
		x.Issue = issue
		return x, nil
	}
	window := x.Extra
	window.Target = x.Total
	planned := forecast(p, saved, inlet, in, manual, window)
	in.Extras = nil
	base := forecast(p, saved, inlet, in, manual, window)
	if planned.ready == nil {
		x.Issue = "timeout"
		return x, nil
	}
	x.ReadyAt = planned.ready
	x.HeatingMinutes = int(math.Round(planned.untilReadyWh / p.Tank.HeaterW * 60))
	x.ExtraEUR = max(0, planned.wh-base.wh) * d.Config.TariffEURPerKWh / 1000
	return x, nil
}

type projection struct {
	ready            *time.Time
	wh, untilReadyWh float64
}

// No future draws or weather are assumed. Sample readiness each minute and
// re-evaluate at the regular cadence and at the requested time.
func forecast(p policy.Params, state store.Estimate, inlet float64, in schedule.Inputs, manual []schedule.Interval, x schedule.Extra) projection {
	var result projection
	var next time.Time
	for state.At.Before(x.End) {
		t := state.At
		if result.ready == nil && !t.Before(x.Start) && p.Tank.Showers(state.TankC, inlet) >= float64(x.Target) {
			result.ready = &t
			result.untilReadyWh = result.wh
		}
		if !t.Before(next) || t.Equal(x.Start) {
			rep := shadow.Report{FinalC: state.TankC, FinalOn: state.On, LastCutoff: state.LastCutoff}
			state.On = decide(p, rep, t, t, false, func(time.Time) float64 { return inlet }, manual, in).On
			next = t.Add(PolicyStep)
			if boundary := in.NextBoundary(t); !boundary.IsZero() && boundary.Before(next) {
				next = boundary
			}
		}
		end := t.Add(min(SimulationStep, x.End.Sub(t)))
		if next.Before(end) {
			end = next
		}
		if t.Before(x.Start) && x.Start.Before(end) {
			end = x.Start
		}
		result.wh += advance(&state, p.Tank, end, end)
	}
	return result
}

// projectionStart applies identical freshness and capacity checks to moved
// and extra showers before simulating either request.
func projectionStart(p policy.Params, in schedule.Inputs, now, start, end time.Time, dec *Decision, saved store.Estimate) (store.Estimate, float64, string) {
	if dec == nil || dec.Stale || dec.TankC == nil || dec.InletC == nil || now.Sub(dec.At) > 2*PolicyStep {
		return saved, 0, "stale"
	}
	inlet := *dec.InletC
	if p.Tank.Showers(p.Tank.CutoffC, inlet) < float64(p.Rules.Peak(start, end, now, in)) {
		return saved, inlet, "capacity"
	}
	if dec.Uncertain {
		return saved, inlet, "uncertain"
	}
	saved.At, saved.TankC, saved.On = dec.At, *dec.TankC, dec.On
	advance(&saved, p.Tank, now, dec.At.Add(PolicyStep))
	return saved, inlet, ""
}
