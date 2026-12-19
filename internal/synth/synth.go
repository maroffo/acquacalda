// ABOUTME: Synthetic plug samples of an always-on water heater, for tests of the engine, the commands and the e2e replay
// ABOUTME: A thermostat that restarts a few kelvin below the cutoff, standing losses, instant draws and data holes

// Package synth generates plug samples for tests. It is imported only by tests, never by the
// service: the samples come from the tank model of internal/tank driven by a simple rod
// thermostat, so a test can place draws and data holes and know what the engine should find.
package synth

import (
	"slices"
	"time"

	"github.com/maroffo/acquacalda/internal/cycles"
	"github.com/maroffo/acquacalda/internal/schedule"
	"github.com/maroffo/acquacalda/internal/store"
	"github.com/maroffo/acquacalda/internal/tank"
)

// Scenario is an always-on plug over [Start, End), sampled every Every.
type Scenario struct {
	Tank     tank.Params
	RestartK float64 // the thermostat restarts the heater this far below the cutoff
	InletC   float64
	Start    time.Time
	End      time.Time
	Every    time.Duration
	StartC   float64             // tank temperature at Start, heater off
	Draws    []cycles.Draw       // heat taken from the tank, applied in the sample interval containing At
	Holes    []schedule.Interval // no samples are recorded in these intervals
}

// Default is an 80 L, 1240 W tank full at 90 °C, losing 60 W at the cutoff, restarting 3 K
// below it, inlet at 10 °C, sampled every 30 seconds, starting full.
func Default(start, end time.Time) Scenario {
	return Scenario{
		Tank: tank.Params{
			Liters: 80, HeaterW: 1240, CutoffC: 90, AmbientC: 18, LossWAtCutoff: 60,
			UsableFraction: 0.85, ShowerLiters: 65, MixC: 38, MinUsefulC: 40,
		},
		RestartK: 3,
		InletC:   10,
		Start:    start,
		End:      end,
		Every:    30 * time.Second,
		StartC:   90,
	}
}

// Samples runs the scenario. Every sample has the plug on; PowerW is HeaterW while the
// thermostat lets the heater run, zero otherwise, and the mean power of the interval in which
// the thermostat cuts. So the samples, integrated as the engine does, give exactly the heat
// delivered: a real plug sampled at random instants is right on average, since it misses part
// of the interval at switch-on and adds part at the cutoff, while here the heater always
// starts on a sample and only the cutoff falls inside an interval.
func (s Scenario) Samples() []store.Sample {
	draws := slices.SortedFunc(slices.Values(s.Draws), func(a, b cycles.Draw) int { return a.At.Compare(b.At) })
	p := s.Tank
	temp, heating := s.StartC, false
	next := 0
	var out []store.Sample
	for t := s.Start; t.Before(s.End); t = t.Add(s.Every) {
		if !heating && temp <= p.CutoffC-s.RestartK {
			heating = true
		}
		power := 0.0
		if heating {
			power = p.HeaterW
		}
		metered := power
		if heating && p.HeatWh(temp, power, s.Every) < power*s.Every.Hours() {
			heating = false // the thermostat cut the heater during this interval
			metered = p.HeatWh(temp, power, s.Every) / s.Every.Hours()
		}
		if !s.inHole(t) {
			out = append(out, store.Sample{At: t, On: true, PowerW: metered})
		}
		temp = p.Step(temp, power, s.Every)
		end := t.Add(s.Every)
		for ; next < len(draws) && draws[next].At.Before(end); next++ {
			temp = p.Draw(temp, draws[next].EnergyWh, s.InletC)
		}
	}
	return out
}

func (s Scenario) inHole(t time.Time) bool {
	for _, h := range s.Holes {
		if h.Contains(t) {
			return true
		}
	}
	return false
}
