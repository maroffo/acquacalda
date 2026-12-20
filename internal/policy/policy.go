// ABOUTME: Decides whether the heater should be on at an instant, with the reason, from the tank estimate and the schedule
// ABOUTME: Manual override, weekly full charge, preheat over a horizon, hysteresis; also tells failsafe timers from manual starts

// Package policy turns the estimated tank temperature and the shower floor into an on/off
// decision. It is pure: the caller supplies the state and keeps the previous decision.
package policy

import (
	"time"

	"github.com/maroffo/acquacalda/internal/schedule"
	"github.com/maroffo/acquacalda/internal/tank"
)

// Reasons attached to a Decision, shown to the user.
const (
	ReasonManual        = "manuale"
	ReasonWeeklyCharge  = "carica settimanale"
	ReasonBelowRequired = "sotto il richiesto"
	ReasonHysteresis    = "isteresi"
	ReasonReady         = "pronto"
	ReasonLowNeed       = "fascia di risparmio"
)

// cutoffMarginK: hysteresis stops this close to the cutoff, where the thermostat takes over.
const cutoffMarginK = 0.5

// WeeklyCharge is the weekly heat-to-cutoff (legionella and recalibration of the estimate).
// A zero MaxDuration disables it.
type WeeklyCharge struct {
	Weekday     time.Weekday
	Start       schedule.Clock
	MaxDuration time.Duration
}

// Params are the policy settings.
type Params struct {
	Tank              tank.Params
	Rules             schedule.Rules
	HysteresisK       float64       // once on, keep heating up to RequiredC + HysteresisK
	PreheatMargin     time.Duration // start heating this much earlier than the nominal rate needs
	Horizon           time.Duration // how far ahead the requirement looks
	Step              time.Duration // sampling of the horizon
	WeeklyCharge      WeeklyCharge
	FailsafeTimers    []schedule.Clock // daily times at which the plug's own timers switch it on
	FailsafeTolerance time.Duration    // a switch-on this close to a timer time is the timer
}

// State is what the policy knows at Now.
type State struct {
	Now             time.Time
	TankC, InletC   float64
	HeaterCommanded bool      // the policy's previous decision, for hysteresis
	ManualUntil     time.Time // zero if no manual override
	LastCutoff      time.Time // last thermostat cutoff seen
	Inputs          schedule.Inputs
}

// Decision is the outcome at Now. RequiredC and TargetC are -Inf when nothing is required
// within the horizon.
type Decision struct {
	On        bool
	Reason    string
	RequiredC float64 // tank temperature needed now to meet every floor in the horizon
	TargetC   float64 // where hysteresis stops heating
	Need      schedule.Need
}

// Source tells who switched the plug on.
type Source string

// Sources of a switch-on not commanded by the service.
const (
	SourceTimer  Source = "timer"
	SourceManual Source = "manuale"
)

// Decide applies, in order: manual override, weekly full charge, required temperature with
// hysteresis. RequiredC, TargetC and Need are filled in whatever the reason.
func Decide(p Params, s State) Decision {
	need := p.Rules.Floor(s.Now, s.Inputs)
	required := requiredC(p, s, need)
	// Evaluate reservations at their exact deadline, separately from the
	// ordinary floor scan whose upper bound excludes exceptional demand.
	for _, x := range s.Inputs.Extras {
		if !x.Known(s.Now) {
			continue
		}
		if !s.Now.Before(x.Start) && x.Target > need.Showers {
			need = schedule.Need{Showers: x.Target, Reason: "docce extra"}
		}
		lead := max(time.Duration(0), x.Start.Sub(s.Now)-p.PreheatMargin)
		target := p.Tank.TempFor(float64(x.Target), s.InletC)
		required = max(required, target-p.Tank.HeatRateKPerHour()*lead.Hours())
	}
	required = min(required, p.Tank.CutoffC)
	d := Decision{
		RequiredC: required,
		TargetC:   min(required+p.HysteresisK, p.Tank.CutoffC),
		Need:      need,
	}
	switch {
	case s.ManualUntil.After(s.Now):
		d.On, d.Reason = true, ReasonManual
	case inWeeklyCharge(p, s):
		d.On, d.Reason = true, ReasonWeeklyCharge
	case s.TankC < required:
		d.On, d.Reason = true, ReasonBelowRequired
	case s.HeaterCommanded && s.TankC < required+p.HysteresisK && s.TankC < p.Tank.CutoffC-cutoffMarginK:
		d.On, d.Reason = true, ReasonHysteresis
	case need.Showers == 0:
		d.Reason = ReasonLowNeed
	default:
		d.Reason = ReasonReady
	}
	return d
}

// requiredC is the highest, over the horizon sampled every Step, of the temperature each floor
// needs minus what the heater can add between now and then (after the preheat margin). now is
// the floor at offset zero, already computed by the caller.
//
// The scan stops as soon as no later sample can raise the result: a floor never exceeds
// Rules.BaseShowers, so no sample can ask for more than TempFor(BaseShowers) minus its decay,
// and the decay only grows with the offset.
func requiredC(p Params, s State, now schedule.Need) float64 {
	rate := p.Tank.HeatRateKPerHour()
	margin := p.PreheatMargin.Hours()
	upper := p.Tank.TempFor(float64(p.Rules.BaseShowers), s.InletC)
	best := p.Tank.TempFor(float64(now.Showers), s.InletC)
	if p.Step <= 0 {
		return best
	}
	for off := p.Step; off <= p.Horizon; off += p.Step {
		decay := rate * max(0, off.Hours()-margin)
		if upper-decay <= best {
			break
		}
		showers := p.Rules.Floor(s.Now.Add(off), s.Inputs).Showers
		best = max(best, p.Tank.TempFor(float64(showers), s.InletC)-decay)
	}
	return best
}

// inWeeklyCharge reports whether Now is inside the latest weekly charge window that started
// at or before Now, and no cutoff has been seen since that window started.
func inWeeklyCharge(p Params, s State) bool {
	wc := p.WeeklyCharge
	if wc.MaxDuration <= 0 {
		return false
	}
	loc := p.Rules.Loc()
	local := s.Now.In(loc)
	y, m, d := local.Date()
	back := (int(local.Weekday()) - int(wc.Weekday) + 7) % 7
	start := wc.Start.On(y, m, d-back, loc)
	if start.After(s.Now) {
		start = wc.Start.On(y, m, d-back-7, loc)
	}
	return s.Now.Before(start.Add(wc.MaxDuration)) && s.LastCutoff.Before(start)
}

// ClassifyOn tells whether a switch-on at `at` that the service did not command came from a
// failsafe timer (within FailsafeTolerance of a timer time, on the wall clock of Rules.Location)
// or from a person.
func ClassifyOn(p Params, at time.Time) Source {
	loc := p.Rules.Loc()
	y, m, d := at.In(loc).Date()
	for _, c := range p.FailsafeTimers {
		for day := d - 1; day <= d+1; day++ {
			diff := at.Sub(c.On(y, m, day, loc))
			if diff.Abs() <= p.FailsafeTolerance {
				return SourceTimer
			}
		}
	}
	return SourceManual
}
