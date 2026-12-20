// ABOUTME: Checks how relay feedback changes reserve and energy after a hidden draw.
// ABOUTME: All heater states, measurements and timers are synthetic and local to tests.

package engine

import (
	"slices"
	"testing"
	"time"
)

func TestPhase3HiddenDraw(t *testing.T) {
	idle := runTrial(t, followShadow, 0)
	draw := runTrial(t, followShadow, 3200)
	if !slices.Equal(idle.readings, draw.readings) || idle.short != 0 || draw.short < 4*time.Hour {
		t.Fatal("the hidden draw should deplete only the test tank without a meter signal")
	}
	if draw.unknown < draw.short || draw.estimate < 2 || draw.ready >= 2 {
		t.Fatal("a fresh power sample cannot establish the remaining reserve")
	}
}

func TestPhase3Feedback(t *testing.T) {
	for _, wh := range []float64{0, 600, 3200} {
		normal := runTrial(t, followShadow, wh)
		cautious := runTrial(t, heatIfUnknown, wh)
		probe := runTrial(t, idealProbe, wh)
		traditional := runTrial(t, thermostatOnly, wh)
		for _, x := range []trialResult{normal, cautious, probe, traditional} {
			t.Logf("%s draw=%.0f Wh short=%v unknown=%v ready=%.2f heat=%.1f Wh adjusted=%.1f Wh changes=%d",
				x.mode, wh, x.short, x.unknown, x.ready, x.wh, x.adjusted, x.changes)
			if x.ready < 0 || x.wh < 0 || x.adjusted < x.wh || x.cold != 0 {
				t.Fatal("unexpected energy balance or unsatisfied initial draw")
			}
		}
		if wh < 3200 && (normal.short != 0 || probe.short != 0 || cautious.short != 0) {
			t.Fatal("unexpected shortage on a small or absent draw")
		}
		if wh == 3200 {
			if probe.short <= 0 || probe.short >= normal.short || probe.ready < 2 || cautious.ready < 2 {
				t.Fatal("the two alternatives should recover the reserve after the draw")
			}
			if cautious.adjusted <= probe.adjusted || probe.adjusted >= traditional.adjusted {
				t.Fatal("expected higher standing losses when heating back to cutoff")
			}
		}
	}
}

func TestPhase3Outage(t *testing.T) {
	// Losing the service does not change the last relay state. Only the
	// independent timer can restore power during this simulated outage.
	const start, end = 45 * time.Minute, 5 * time.Hour
	const timer = 2*time.Hour + 13*time.Minute
	fault := trialOptions{downFrom: start, downUntil: end}
	without := fault.run(t, followShadow, 3200)
	fault.timer = timer
	with := fault.run(t, followShadow, 3200)
	if without.short != 5*time.Hour || with.short >= without.short {
		t.Fatal("the outage must leave the relay off until the independent timer")
	}
	at := with.readings[0].At
	for i, x := range with.readings {
		elapsed := x.At.Sub(at)
		if elapsed >= start && elapsed < end {
			if without.readings[i].On || x.On != (elapsed >= timer) {
				t.Fatalf("unexpected relay change during outage at %v", elapsed)
			}
		}
	}
	if with.resume == nil || !with.resume.Uncertain || with.resume.Stale {
		t.Fatal("fresh reading after a gap must not immediately certify the reserve")
	}
	t.Logf("outage: shortage without timer %v, with independent timer %v", without.short, with.short)
}

func TestPhase3ProbeBias(t *testing.T) {
	// A hypothetical measurement above the true mean can mask a shortage.
	ideal := runTrial(t, idealProbe, 3200)
	high := trialOptions{bias: 5}.run(t, idealProbe, 3200)
	if high.short <= ideal.short || high.ready >= 2 {
		t.Fatal("a positively biased probe should leave less than the requested reserve")
	}
	t.Logf("ideal: short %v, ready %.2f; biased: short %v, ready %.2f", ideal.short, ideal.ready, high.short, high.ready)
}

func TestPhase3SecondDraw(t *testing.T) {
	// Try another draw after the ideal controller has had time to replenish.
	later := trialOptions{secondWh: 3700}
	blind := later.run(t, followShadow, 3200)
	probe := later.run(t, idealProbe, 3200)
	if blind.cold != 1 || probe.cold != 0 {
		t.Fatalf("unsatisfied draws: blind=%d, probe=%d", blind.cold, probe.cold)
	}
}

func TestPhase3StaleCannotOverrideTimer(t *testing.T) {
	// Keep the evaluator running but remove meter samples. A stale OFF
	// recommendation must not undo the external timer's recovery.
	fault := trialOptions{
		downFrom: 45 * time.Minute, downUntil: 5 * time.Hour,
		timer: 2*time.Hour + 13*time.Minute, meterOnly: true,
	}
	x := fault.run(t, followShadow, 3200)
	if x.staleChecks == 0 || x.resume == nil || x.resume.Stale || !x.resume.Uncertain {
		t.Fatal("expected expired checks followed by a fresh but uncertain reading")
	}
	for _, reading := range x.readings {
		elapsed := reading.At.Sub(x.readings[0].At)
		if elapsed >= fault.timer && elapsed < fault.downUntil && !reading.On {
			t.Fatal("stale decision overrode the timer")
		}
	}
}
