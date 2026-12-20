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
