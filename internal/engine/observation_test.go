// ABOUTME: Synthetic checks of the limits of plug observations during a heating cycle.
// ABOUTME: Compares two offline responses to an open cycle on the same recorded inputs.

package engine

import (
	"slices"
	"testing"
	"time"

	"github.com/maroffo/acquacalda/internal/config"
	"github.com/maroffo/acquacalda/internal/cycles"
	"github.com/maroffo/acquacalda/internal/store"
	"github.com/maroffo/acquacalda/internal/synth"
)

func TestLiveOpenCycleTradeoff(t *testing.T) {
	for _, wh := range []float64{0, 600, 3200} {
		r := newLiveReplay(t, liveTrace(wh), 0.85)
		normal, cautious := r.compareHeating(wh)
		t.Logf("draw %.0f Wh, reserve short %v vs %v, extra %.1f Wh (%.1f Wh after final heat adjustment)", wh, normal.short, cautious.short, cautious.wh-normal.wh, cautious.adjusted-normal.adjusted)
		if cautious.adjusted <= normal.adjusted {
			t.Error("expected extra standing losses from earlier heating")
		}
		if wh < 3200 && (normal.short != 0 || cautious.short != 0) {
			t.Error("unexpected shortage on small or absent draw")
		}
		if wh == 3200 {
			if normal.short <= cautious.short || cautious.short < 15*time.Minute {
				t.Error("earlier heating should shorten but not prevent the shortage")
			}
			// The final replay credits heat from decisions made in hindsight.
			// Applying only decisions available at the time leaves a different state.
			cfg := r.deps.Config
			tank := Params(cfg, r.deps.Location).Tank
			showers := tank.Showers(normal.temp, cfg.Termometri.FallbackInletC)
			if showers >= 2 || *r.full.Decision.Showers < 2 || r.full.Shadows[0].KWh <= normal.wh/1000 {
				t.Fatal("expected unrecovered reserve despite a ready retrospective tank")
			}
			t.Logf("final reserve with prefix decisions %.2f showers, retrospective %.2f", showers, *r.full.Decision.Showers)
		}
	}
}

func TestLiveUnobservedDraws(t *testing.T) {
	s := synth.Default(monday, monday.Add(6*time.Hour))
	s.StartC = s.Tank.CutoffC - s.RestartK
	s.Draws = []cycles.Draw{{At: drawTime, EnergyWh: 600}, {At: drawTime.Add(12 * time.Minute), EnergyWh: 2600}}
	samples := sampleTrace(s.Samples())
	r := newLiveReplay(t, samples, 0.85)
	if len(r.full.Draws) != 1 || r.full.Shadows[0].DeficitMinutes < 15 {
		t.Fatal("two draws during one cycle should be reconstructed as one")
	}
	at := drawTime.Add(20 * time.Minute)
	r.deps.Config.Schedule.Night = config.Window{Start: config.Clock{}, End: config.Clock{Hour: 2}}
	inside := r.at(at)
	outside := r.at(at.Add(time.Hour))
	if inside.Decision.Need != 0 || outside.Decision.Need != 2 || !inside.EndStateApproximate || !outside.EndStateApproximate {
		t.Fatal("the cycle remains unresolved across the low-need boundary")
	}
	i := samples.index(at)
	stopped := newLiveReplay(t, samples[:i], 0.85)
	if !stopped.at(at.Add(2 * time.Minute)).Decision.Stale {
		t.Fatal("delayed reading not marked stale")
	}
	// Once the relay is off a draw can occur with no corresponding power signal.
	off := slices.Clone(samples[:i+1])
	off[i].On = false
	off[i].PowerW = 0
	interrupted := newLiveReplay(t, off, 0.85)
	if !interrupted.full.EndStateApproximate || len(interrupted.full.Draws) != 0 || interrupted.full.Decision.Stale {
		t.Fatal("fresh relay-off sample must not be interpreted as a thermostat cutoff")
	}
}

type heatingTrial struct {
	temp, wh, adjusted float64
	short              time.Duration
}

// Both trials see the same always-on meter trace. Only the test tank sees the
// true draw. This isolates response delay without predicting relay feedback.
func (r *liveReplay) compareHeating(drawWh float64) (normal, cautious heatingTrial) {
	cfg := r.deps.Config
	tk := Params(cfg, r.deps.Location).Tank
	inlet := cfg.Termometri.FallbackInletC
	normal.temp, cautious.temp = tk.CutoffC, tk.CutoffC
	for i, s := range r.samples {
		if s.At.Before(r.full.Start) || i+1 == len(r.samples) {
			continue
		}
		next := r.samples[i+1].At
		dt := next.Sub(s.At)
		on, pending := false, false
		if s.At.After(r.full.Start) {
			result := r.at(s.At)
			on = result.Decision.On
			pending = result.EndStateApproximate && s.On && s.PowerW > CycleThresholdW
		}
		advance := func(trial *heatingTrial, heat bool) {
			if tk.Showers(trial.temp, inlet) < float64(cfg.Shower.BaseCount) {
				trial.short += dt
			}
			power := 0.0
			if heat {
				power = tk.HeaterW
			}
			trial.wh += tk.HeatWh(trial.temp, power, dt)
			trial.temp = tk.Step(trial.temp, power, dt)
			if s.At.Equal(drawTime) {
				trial.temp = tk.Draw(trial.temp, drawWh, inlet)
			}
		}
		advance(&normal, on)
		advance(&cautious, on || pending)
	}
	for _, trial := range []*heatingTrial{&normal, &cautious} {
		trial.adjusted = trial.wh + (tk.CutoffC-trial.temp)*tk.CapacityWhPerK()
	}
	return normal, cautious
}

// A synthetic relay feeds power readings back to the next evaluation. A single
// simulated on interval at the end exposes whether the thermostat is calling.
func TestLiveRelayFeedback(t *testing.T) {
	idle := fakeRelayTrace(t, 0)
	draw := fakeRelayTrace(t, 3200)
	last := len(draw.readings) - 1
	if last < 1 || len(idle.readings) != last+1 || !slices.Equal(idle.readings[:last], draw.readings[:last]) {
		t.Fatal("the draw should be unobservable while power is disconnected")
	}
	if idle.ready < 2 || draw.ready >= 2 || draw.estimate < 2 {
		t.Fatalf("idle %.2f showers, after draw %.2f, estimated %.2f", idle.ready, draw.ready, draw.estimate)
	}
	for _, s := range draw.readings[:last] {
		if s.On || s.PowerW != 0 {
			t.Fatal("expected an unpowered test tank between anchor and probe")
		}
	}
	if !draw.readings[last].On || draw.readings[last].PowerW <= CycleThresholdW || idle.readings[last].PowerW != 0 {
		t.Fatal("the simulated on interval should reveal a demand for heat only in the draw case")
	}
	t.Logf("before synthetic probe: idle %.2f showers, after draw %.2f, estimated %.2f", idle.ready, draw.ready, draw.estimate)
}

type relayTrial struct {
	readings        sampleTrace
	ready, estimate float64
}

func fakeRelayTrace(t *testing.T, drawWh float64) relayTrial {
	t.Helper()
	// Use the common first cutoff as the known full state. Only the initial
	// samples enter the store before the feedback loop starts.
	r := newLiveReplay(t, liveTrace(0), 0.85)
	start := r.full.Start
	samples := slices.Clone(r.samples[:r.samples.index(start)+1])
	cfg := r.deps.Config
	tk := Params(cfg, r.deps.Location).Tank
	inlet := cfg.Termometri.FallbackInletC
	probe := drawTime.Add(20 * time.Minute)
	dt := cfg.Plug.PollInterval
	temp := tk.CutoffC
	var trial relayTrial
	var enabled, heating bool
	for at := start.Add(dt); !at.After(probe); at = at.Add(dt) {
		heating = heating || temp <= tk.CutoffC-cfg.Tank.ThermostatBandK
		powered := enabled || at.Equal(probe)
		sample := store.Sample{At: at, On: powered}
		if powered && heating {
			sample.PowerW = tk.HeaterW
		}
		trial.readings = append(trial.readings, sample)
		if at.Equal(probe) {
			break
		}
		samples = append(samples, sample)
		r.deps.Store = samples
		decision := r.at(at).Decision
		trial.estimate = *decision.Showers
		enabled = decision.On
		if tk.HeatWh(temp, sample.PowerW, dt) < sample.PowerW*dt.Hours() {
			heating = false
		}
		temp = tk.Step(temp, sample.PowerW, dt)
		if at.Equal(drawTime) {
			temp = tk.Draw(temp, drawWh, inlet)
		}
	}
	trial.ready = tk.Showers(temp, inlet)
	return trial
}
