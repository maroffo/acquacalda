// ABOUTME: Projects 24 elapsed hours from the current dry-run tank without future draws.
// ABOUTME: Compares a proposed shower edit with the confirmed schedule on identical inputs.

package engine

import (
	"context"
	"time"

	"github.com/maroffo/acquacalda/internal/policy"
	"github.com/maroffo/acquacalda/internal/schedule"
	"github.com/maroffo/acquacalda/internal/store"
)

type Forecast struct {
	From     time.Time `json:"from"`
	To       time.Time `json:"to"`
	Issue    string    `json:"issue,omitempty"`
	Current  *Scenario `json:"current,omitempty"`
	Proposed *Scenario `json:"proposed,omitempty"`
}

type Scenario struct {
	Points []ForecastPoint `json:"points"`
	KWh    float64         `json:"kwh"`
	EUR    float64         `json:"eur"`
}

type ForecastPoint struct {
	At         time.Time `json:"at"`
	TankC      float64   `json:"tank_c"`
	Showers    *float64  `json:"showers"`
	Need       int       `json:"need"`
	NeedReason string    `json:"need_reason"`
	On         bool      `json:"on"`
	Reason     string    `json:"reason"`
	EUR        float64   `json:"eur"`
}

// Forecast24 accepts either a validated extra replacement or a single change.
// Both projections use one schedule snapshot. No estimate or reservation is saved.
func Forecast24(ctx context.Context, d Deps, now time.Time, dec *Decision, saved store.Estimate, extra *schedule.Extra, change *schedule.Change) (Forecast, error) {
	out := Forecast{From: now, To: now.Add(24 * time.Hour)}
	if !freshEstimate(now, dec) {
		out.Issue = "stale"
		return out, nil
	}
	if dec.Uncertain {
		out.Issue = "uncertain"
		return out, nil
	}
	p := Params(d.Config, d.Location)
	in, manual, err := d.inputs(ctx, now.AddDate(0, 0, -1), out.To.Add(p.Horizon+time.Second))
	if err != nil {
		return out, err
	}
	initial := projectedState(p, now, dec, saved)
	run := func() *Scenario {
		s := &Scenario{}
		simulate(p, initial, *dec.InletC, in, manual, out.To, nil, func(decision *Decision, wh float64) {
			s.KWh = wh / 1000
			s.EUR = s.KWh * d.Config.TariffEURPerKWh
			s.Points = append(s.Points, ForecastPoint{
				At: decision.At, TankC: *decision.TankC, Showers: decision.Showers,
				Need: decision.Need, NeedReason: decision.NeedReason, On: decision.On,
				Reason: decision.Reason, EUR: s.EUR,
			})
		})
		return s
	}
	out.Current = run()
	if extra != nil {
		in.Extras = []schedule.Extra{*extra}
	}
	if change != nil {
		in.Changes = append(in.Changes, *change)
	}
	if extra != nil || change != nil {
		out.Proposed = run()
	}
	return out, nil
}

func freshEstimate(now time.Time, dec *Decision) bool {
	return dec != nil && !dec.Stale && dec.TankC != nil && dec.InletC != nil && now.Sub(dec.At) <= 2*PolicyStep
}

func projectedState(p policy.Params, now time.Time, dec *Decision, saved store.Estimate) store.Estimate {
	saved.At, saved.TankC, saved.On = dec.At, *dec.TankC, dec.On
	advance(&saved, p.Tank, now, dec.At.Add(PolicyStep))
	return saved
}
