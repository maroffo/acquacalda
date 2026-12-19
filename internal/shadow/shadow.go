// ABOUTME: Shadow tank simulation: a simulated tank driven by the policy and fed with the draws inferred from real data
// ABOUTME: Reports heater energy, cold showers, minutes below the shower floor and a 5-minute timeline, without touching the plug

// Package shadow answers "what would have happened" before the service controls the plug: a
// simulated tank, switched by the policy, receives the water draws seen in the real data.
package shadow

import (
	"math"
	"slices"
	"time"

	"github.com/maroffo/acquacalda/internal/cycles"
	"github.com/maroffo/acquacalda/internal/policy"
	"github.com/maroffo/acquacalda/internal/schedule"
)

// timelineEvery is the spacing of the timeline points.
const timelineEvery = 5 * time.Minute

// Inputs describe one simulation run over [Start, End).
type Inputs struct {
	Start, End time.Time
	Step       time.Duration // simulation step; zero or negative means one minute
	InitialC   float64       // usually the cutoff: the run starts from a full tank
	Draws      []cycles.Draw // need not be sorted; draws outside [Start, End) are ignored
	Inlet      func(time.Time) float64
	Schedule   schedule.Inputs
	Manual     []schedule.Interval // manual switch-ons, each lasting its interval
	Gaps       []schedule.Interval // periods in which the draws were not seen one by one; reported as they overlap the run
	// AlwaysOn commands the heater on at every step, whatever the policy decides: the water
	// heater left on, as during the dry run. The thermostat still caps the tank at the cutoff.
	AlwaysOn bool
}

// ColdShower is a draw that found less usable heat in the shadow tank than it took.
type ColdShower struct {
	At          time.Time
	DrawWh      float64
	AvailableWh float64
}

// Point is the shadow state at At, before that step's heating and draws.
type Point struct {
	At        time.Time
	TankC     float64
	RequiredC float64 // -Inf when nothing is required within the policy horizon
	On        bool
	Need      int
}

// Report summarizes a run. EnergyWh is the heat the shadow heater actually put into the
// water (the thermostat limits it near the cutoff); HeaterOn is the same energy expressed as
// time at full power. FinalC, FinalOn and LastCutoff are the state at End, after the last
// step, so a caller can take the next decision from there.
type Report struct {
	EnergyWh, DrawWh float64
	HeaterOn         time.Duration
	ColdShowers      []ColdShower
	DeficitMinutes   int // minutes with a shower floor above zero and fewer showers in the tank
	Timeline         []Point
	Gaps             []schedule.Interval
	FinalC           float64   // tank temperature at End
	FinalOn          bool      // the last decision of the run; false for an empty run
	LastCutoff       time.Time // last thermostat cutoff of the shadow tank; zero if none
}

// Simulate runs the shadow tank from in.Start to in.End. At each step it asks the policy for a
// decision, heats (at most to the cutoff), applies losses, then applies the draws falling in
// the step. The last step is shortened to end exactly at in.End. The cutoff seen by the shadow is fed back to the policy for the weekly charge.
// in.Inlet must not be nil.
func Simulate(p policy.Params, in Inputs) Report {
	step := in.Step
	if step <= 0 {
		step = time.Minute
	}
	tk := p.Tank
	draws := in.Draws
	if !slices.IsSortedFunc(draws, byTime) {
		draws = slices.SortedFunc(slices.Values(draws), byTime)
	}
	next := 0
	for next < len(draws) && draws[next].At.Before(in.Start) {
		next++
	}

	var r Report
	temp := in.InitialC
	var lastCutoff time.Time
	if temp >= tk.CutoffC {
		lastCutoff = in.Start
	}
	commanded := false
	var onHours float64
	var deficit time.Duration
	nextPoint := in.Start

	for t := in.Start; t.Before(in.End); t = t.Add(step) {
		dt := min(step, in.End.Sub(t))
		inlet := in.Inlet(t)
		d := policy.Decide(p, policy.State{
			Now: t, TankC: temp, InletC: inlet,
			HeaterCommanded: commanded,
			ManualUntil:     manualUntil(in.Manual, t),
			LastCutoff:      lastCutoff,
			Inputs:          in.Schedule,
		})
		if in.AlwaysOn {
			d.On = true
		}
		commanded = d.On

		if !t.Before(nextPoint) {
			r.Timeline = append(r.Timeline, Point{At: t, TankC: temp, RequiredC: d.RequiredC, On: d.On, Need: d.Need.Showers})
			nextPoint = nextPoint.Add(timelineEvery)
		}
		if d.Need.Showers > 0 && tk.Showers(temp, inlet) < float64(d.Need.Showers) {
			deficit += dt
		}

		if d.On && tk.HeaterW > 0 {
			heat := tk.HeatWh(temp, tk.HeaterW, dt)
			r.EnergyWh += heat
			onHours += heat / tk.HeaterW
			if heat < tk.HeaterW*dt.Hours() {
				lastCutoff = t.Add(dt) // the thermostat stopped the heater during this step
			}
			temp = tk.Step(temp, tk.HeaterW, dt)
		} else {
			temp = tk.Step(temp, 0, dt)
		}

		end := t.Add(dt) // never after in.End: draws at or after the end stay out
		for ; next < len(draws) && draws[next].At.Before(end); next++ {
			dr := draws[next]
			r.DrawWh += dr.EnergyWh
			if avail := tk.UsableWh(temp, inlet); dr.EnergyWh > avail {
				r.ColdShowers = append(r.ColdShowers, ColdShower{At: dr.At, DrawWh: dr.EnergyWh, AvailableWh: avail})
			}
			temp = tk.Draw(temp, dr.EnergyWh, inlet)
		}
	}

	r.HeaterOn = time.Duration(math.Round(onHours * float64(time.Hour)))
	r.FinalC, r.FinalOn, r.LastCutoff = temp, commanded, lastCutoff
	r.DeficitMinutes = int(deficit / time.Minute)
	r.Gaps = clip(in.Gaps, in.Start, in.End)
	return r
}

func byTime(a, b cycles.Draw) int { return a.At.Compare(b.At) }

// manualUntil is the latest end among the manual intervals covering t, or zero.
func manualUntil(manual []schedule.Interval, t time.Time) time.Time {
	var until time.Time
	for _, iv := range manual {
		if iv.Contains(t) && iv.End.After(until) {
			until = iv.End
		}
	}
	return until
}

// clip returns the parts of the intervals that overlap [start, end), in input order.
func clip(ivs []schedule.Interval, start, end time.Time) []schedule.Interval {
	var out []schedule.Interval
	for _, iv := range ivs {
		s, e := maxTime(iv.Start, start), minTime(iv.End, end)
		if s.Before(e) {
			out = append(out, schedule.Interval{Start: s, End: e})
		}
	}
	return out
}

func maxTime(a, b time.Time) time.Time {
	if a.After(b) {
		return a
	}
	return b
}

func minTime(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}
