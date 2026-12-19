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
	// heater left on, as during the dry run. The heater then follows its own thermostat: after
	// a cutoff it stays off until the tank has cooled ThermostatBandK below the cutoff, then
	// heats back to the cutoff. A run starting at the cutoff starts just after a cutoff.
	// ThermostatBandK is used only with AlwaysOn; zero tops the tank up at every step.
	AlwaysOn        bool
	ThermostatBandK float64
}

// ColdShower is a draw that found less usable heat in the shadow tank than it took.
type ColdShower struct {
	At          time.Time
	DrawWh      float64
	AvailableWh float64
}

// Point is the shadow state at At, before that step's heating and draws.
type Point struct {
	At         time.Time
	TankC      float64
	RequiredC  float64 // -Inf when nothing is required within the policy horizon
	On         bool
	Need       int
	NeedReason string
}

// Day holds heat actually delivered during one local day and the closing tank state.
type Day struct {
	Day              time.Time
	EnergyWh, FinalC float64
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
	Days             []Day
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
	resting := false // after a cutoff the thermostat waits for the band; at the cutoff, the first step cuts
	var onHours float64
	var deficit time.Duration
	nextPoint := in.Start
	loc := p.Rules.Loc()
	y, m, day := in.Start.In(loc).Date()
	midnight := time.Date(y, m, day, 0, 0, 0, 0, loc)
	nextDay := midnight.AddDate(0, 0, 1)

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
		heating := d.On
		if in.AlwaysOn {
			d.On = true
			resting = resting && temp > tk.CutoffC-in.ThermostatBandK
			heating = !resting
		}
		commanded = d.On

		if !t.Before(nextPoint) {
			r.Timeline = append(r.Timeline, Point{At: t, TankC: temp, RequiredC: d.RequiredC, On: d.On, Need: d.Need.Showers, NeedReason: d.Need.Reason})
			nextPoint = nextPoint.Add(timelineEvery)
		}
		if d.Need.Showers > 0 && tk.Showers(temp, inlet) < float64(d.Need.Showers) {
			deficit += dt
		}

		power := 0.0
		if heating {
			power = tk.HeaterW
		}
		heat := tk.HeatWh(temp, power, dt)
		// Split the accounting at midnight without moving a policy step or a draw.
		end := t.Add(dt)
		remaining := heat
		for nextDay.Before(end) {
			partial := tk.HeatWh(temp, power, nextDay.Sub(t))
			closing := tk.Step(temp, power, nextDay.Sub(t))
			for i := next; i < len(draws) && draws[i].At.Before(nextDay); i++ {
				closing = tk.Draw(closing, draws[i].EnergyWh, inlet)
			}
			r.record(midnight, partial-(heat-remaining), closing)
			remaining = heat - partial
			midnight = nextDay
			nextDay = midnight.AddDate(0, 0, 1)
		}
		if heating && tk.HeaterW > 0 {
			r.EnergyWh += heat
			onHours += heat / tk.HeaterW
			if heat < tk.HeaterW*dt.Hours() {
				lastCutoff = end
				resting = true
			}
		}
		temp = tk.Step(temp, power, dt)
		for ; next < len(draws) && draws[next].At.Before(end); next++ {
			dr := draws[next]
			r.DrawWh += dr.EnergyWh
			if avail := tk.UsableWh(temp, inlet); dr.EnergyWh > avail {
				r.ColdShowers = append(r.ColdShowers, ColdShower{At: dr.At, DrawWh: dr.EnergyWh, AvailableWh: avail})
			}
			temp = tk.Draw(temp, dr.EnergyWh, inlet)
		}
		r.record(midnight, remaining, temp)
		if end.Equal(nextDay) {
			midnight = nextDay
			nextDay = midnight.AddDate(0, 0, 1)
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

func (r *Report) record(day time.Time, heat, temp float64) {
	if len(r.Days) == 0 || r.Days[len(r.Days)-1].Day != day {
		r.Days = append(r.Days, Day{Day: day})
	}
	d := &r.Days[len(r.Days)-1]
	d.EnergyWh += heat
	d.FinalC = temp
}
