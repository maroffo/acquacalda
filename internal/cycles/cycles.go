// ABOUTME: Heating cycles from plug samples, and the water draws they reveal while the plug is always on
// ABOUTME: Pure functions: energy integration with capped sample intervals, cutoff detection, data-gap tracking

// Package cycles reads heating cycles out of plug samples and infers water draws from them.
//
// With the plug always on, the thermostat cuts off when the tank is full, and any draw makes
// the heater restart within minutes. The energy of a cycle that ends at a cutoff is then the
// heat drawn plus the standing losses since the previous cutoff.
package cycles

import (
	"slices"
	"time"

	"github.com/maroffo/acquacalda/internal/schedule"
)

// Sample is one plug reading.
type Sample struct {
	At     time.Time
	On     bool    // relay state
	PowerW float64 // active power
}

// Cycle is a run of heating samples.
type Cycle struct {
	Start, End    time.Time // End is the time of the first non-heating sample
	EnergyWh      float64
	EndedByCutoff bool          // the plug was still on when heating stopped, with no data gap at the end
	HasGap        bool          // a sample interval longer than maxGap inside the cycle or at its end
	GapBefore     bool          // a sample interval longer than maxGap since the previous cycle ended
	PauseBefore   time.Duration // time since the previous cycle ended; zero for the first cycle
}

// Draw is an inferred water draw: heat taken from the tank. Cycle is the index, in the slice
// given to InferDraws, of the cycle the draw was inferred from; it means nothing elsewhere.
// A draw that no single cycle gives, such as the aggregate draw of a gap, carries -1.
type Draw struct {
	At       time.Time
	EnergyWh float64
	Cycle    int
}

func byTime(a, b Sample) int { return a.At.Compare(b.At) }

// Detect finds heating cycles: runs of samples with PowerW above thresholdW. Each heating
// sample counts its power until the next sample, for at most maxGap. A cycle still heating at
// the last sample has no known end and is not reported. Samples need not be sorted; the
// caller's slice is not modified.
func Detect(samples []Sample, thresholdW float64, maxGap time.Duration) []Cycle {
	if !slices.IsSortedFunc(samples, byTime) {
		samples = slices.SortedFunc(slices.Values(samples), byTime)
	}
	heating := func(i int) bool { return samples[i].PowerW > thresholdW }
	var out []Cycle
	idleFrom := 0 // first sample after the previous cycle's heating
	for i := 0; i < len(samples); {
		if !heating(i) {
			i++
			continue
		}
		start, end := i, i
		for end < len(samples) && heating(end) {
			end++
		}
		if end == len(samples) {
			break
		}
		c := Cycle{Start: samples[start].At, End: samples[end].At}
		for k := start; k < end; k++ {
			dt := samples[k+1].At.Sub(samples[k].At)
			c.HasGap = c.HasGap || dt > maxGap
			c.EnergyWh += samples[k].PowerW * min(dt, maxGap).Hours()
		}
		c.EndedByCutoff = samples[end].On && samples[end].At.Sub(samples[end-1].At) <= maxGap
		c.GapBefore = hasGap(samples[idleFrom:start+1], maxGap)
		if len(out) > 0 {
			c.PauseBefore = c.Start.Sub(out[len(out)-1].End)
		}
		out = append(out, c)
		idleFrom, i = end, end
	}
	return out
}

func hasGap(samples []Sample, maxGap time.Duration) bool {
	for k := 1; k < len(samples); k++ {
		if samples[k].At.Sub(samples[k-1].At) > maxGap {
			return true
		}
	}
	return false
}

// InferDraws walks cycles in time order, as Detect returns them. Every cycle ended by a cutoff
// is an anchor: the tank was full at its End. A clean cycle (ended by cutoff, no gap in it or
// before it) that follows an anchor with nothing unreliable in between yields a draw of its
// energy minus lossW over the time since that anchor, placed lead before the cycle start, if
// at least minDrawWh (and positive).
//
// Any other cycle breaks the chain: from the last anchor to the next one draws are unknown and
// the interval is returned as a gap. A chain still broken after the last cycle yields a gap
// ending at that cycle's End. Cycles before the first anchor yield neither draws nor gaps.
func InferDraws(cs []Cycle, lossW, minDrawWh float64, lead time.Duration) (draws []Draw, gaps []schedule.Interval) {
	var anchor, last time.Time
	anchored, broken := false, false
	for i, c := range cs {
		last = c.End
		if !anchored {
			anchor, anchored = c.End, c.EndedByCutoff
			continue
		}
		clean := c.EndedByCutoff && !c.HasGap && !c.GapBefore
		if clean && !broken {
			if wh := c.EnergyWh - lossW*c.End.Sub(anchor).Hours(); wh > 0 && wh >= minDrawWh {
				draws = append(draws, Draw{At: c.Start.Add(-lead), EnergyWh: wh, Cycle: i})
			}
		}
		broken = broken || !clean
		if c.EndedByCutoff {
			if broken {
				gaps = append(gaps, schedule.Interval{Start: anchor, End: c.End})
				broken = false
			}
			anchor = c.End
		}
	}
	if broken {
		gaps = append(gaps, schedule.Interval{Start: anchor, End: last})
	}
	return draws, gaps
}
