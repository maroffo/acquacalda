// ABOUTME: Exercises a full trial against a fake relay, a local clock and temporary SQLite.
// ABOUTME: Checks start, manual precedence, loss of confirmation, expiry and restart.

package main

import (
	"context"
	"errors"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/maroffo/acquacalda/internal/config"
	"github.com/maroffo/acquacalda/internal/engine"
	"github.com/maroffo/acquacalda/internal/store"
)

type testRelay struct {
	on, badTimers, ignore bool
	writes                []bool
}

func (p *testRelay) State(context.Context) (bool, error) { return p.on, nil }
func (p *testRelay) SetOn(_ context.Context, on bool) error {
	p.writes = append(p.writes, on)
	if !p.ignore {
		p.on = on
	}
	return nil
}
func (p *testRelay) VerifyTimers(context.Context, []int, *time.Location) error {
	if p.badTimers {
		return errors.New("timer absent")
	}
	return nil
}

func trialFixture(t *testing.T) (*trialController, *testRelay, *time.Time) {
	st, err := store.Open(filepath.Join(t.TempDir(), "trial.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	now := serviceT0
	if err := st.ArmTrial(t.Context(), now); err != nil {
		t.Fatal(err)
	}
	x, err := st.Trial(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	cfg := serviceConfig()
	cfg.Schedule.FailsafeTimers = []config.Clock{{Minute: 11}, {Minute: 12}, {Minute: 13}, {Minute: 14}}
	p := &testRelay{on: true}
	c := &trialController{state: x, db: st, plug: p, cfg: cfg, loc: time.UTC, now: func() time.Time { return now }, log: slog.New(slog.DiscardHandler)}
	return c, p, &now
}

func trialTick(t *testing.T, c *trialController, now *time.Time, w float64, want bool) {
	t.Helper()
	*now = now.Add(30 * time.Second)
	on, _ := c.plug.State(t.Context())
	if err := c.db.InsertSample(t.Context(), store.Sample{At: *now, On: on, PowerW: w}); err != nil {
		t.Fatal(err)
	}
	temp := 70.0
	d := &engine.Decision{At: *now, On: want, TankC: &temp, MeterCutoff: serviceT0.Add(90 * time.Second)}
	if err := c.step(t.Context(), d); err != nil {
		t.Fatal(err)
	}
}
func beginTrial(t *testing.T, c *trialController, p *testRelay, now *time.Time) {
	for _, w := range []float64{1200, 1200, 0, 0} {
		trialTick(t, c, now, w, false)
	}
	if len(p.writes) != 0 || c.state.Phase != store.Active {
		t.Fatal(c.state, p.writes)
	}
	trialTick(t, c, now, 0, false)
	if p.on || !c.state.Off || c.state.Pending {
		t.Fatal("missing verified OFF")
	}
}
func TestTrialExpiry(t *testing.T) {
	c, p, now := trialFixture(t)
	beginTrial(t, c, p, now)
	x, err := c.db.Trial(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	c.state = x
	*now = x.End()
	trialTick(t, c, now, 0, false)
	if !p.on || c.state.Phase != store.Finished || len(p.writes) != 2 {
		t.Fatal(c.state, p.writes)
	}
	trialTick(t, c, now, 0, false)
	if len(p.writes) != 2 {
		t.Fatal("control after expiry")
	}
}

func TestTrialGuards(t *testing.T) {
	for _, kind := range []string{"timer", "no cutoff", "stale", "manual off", "manual on", "readback", "stop", "heat", "gap"} {
		t.Run(kind, func(t *testing.T) {
			c, p, now := trialFixture(t)
			switch kind {
			case "timer", "no cutoff":
				p.badTimers = kind == "timer"
				for _, w := range []float64{1200, 1200, 0, 0, 0} {
					if !p.badTimers {
						w = 0
					}
					trialTick(t, c, now, w, false)
				}
				if len(p.writes) != 0 || c.state.Phase == store.Active {
					t.Fatal(c.state, p.writes)
				}
			case "manual off", "readback":
				for _, w := range []float64{1200, 1200, 0, 0} {
					trialTick(t, c, now, w, false)
				}
				p.on = kind == "readback"
				p.ignore = true
				trialTick(t, c, now, 0, false)
				trialTick(t, c, now, 0, true)
				if c.state.Phase != store.Finished || len(p.writes) > 1 || len(p.writes) > 0 && p.writes[0] {
					t.Fatal(c.state, p.writes)
				}
			default:
				beginTrial(t, c, p, now)
				switch kind {
				case "stop":
					if err := c.stop(t.Context()); err != nil {
						t.Fatal(err)
					}
					trialTick(t, c, now, 0, false)
					if !p.on || c.state.Phase != store.Finished {
						t.Fatal(c.state)
					}
				case "heat":
					// Keep a continuous meter trace while the policy waits.
					for range 5 {
						trialTick(t, c, now, 0, true)
					}
					if !p.on || len(p.writes) != 2 {
						t.Fatal(p.writes)
					}
				case "manual on":
					p.on = true
					trialTick(t, c, now, 0, false)
					rows, err := c.db.Overrides(t.Context(), *now, now.Add(time.Hour))
					if err != nil || len(rows) != 1 || !p.on {
						t.Fatal(rows, err, p.writes)
					}
				case "stale", "gap":
					*now = now.Add(5 * time.Minute)
					if kind == "gap" {
						trialTick(t, c, now, 0, true)
					} else if err := c.step(t.Context(), &engine.Decision{Stale: true, On: true}); err != nil {
						t.Fatal(err)
					}
					if len(p.writes) != 1 {
						t.Fatal("blind command")
					}
				}
			}
		})
	}
}

func TestServiceTrialTransition(t *testing.T) {
	c, p, now := trialFixture(t)
	svc := &service{cfg: c.cfg, store: c.db, trial: c, log: c.log, now: c.now, loc: time.UTC, evalEvery: evaluateEvery, window: evaluateWindow}
	cache := &engine.Cache{}
	deps := engine.Deps{Config: c.cfg, Store: c.db, Location: time.UTC}
	for _, w := range []float64{1200, 1200, 0, 0, 0} {
		*now = now.Add(30 * time.Second)
		if err := c.db.InsertSample(t.Context(), store.Sample{At: *now, On: p.on, PowerW: w}); err != nil {
			t.Fatal(err)
		}
		svc.evaluateControl(t.Context(), cache, deps, *now)
	}
	if p.on || !c.state.Off || cache.Current() == nil || *cache.Current().TankC < 89 {
		t.Fatal("missing live decision", c.state, p.writes)
	}
	if err := c.stop(t.Context()); err != nil {
		t.Fatal(err)
	}
	svc.evaluateControl(t.Context(), cache, deps, *now)
	if !p.on || c.state.Phase != store.Finished {
		t.Fatal("stop failed")
	}
}

func TestTrialRequiresExplicitConsent(t *testing.T) {
	if code, _, err := runCLI(t, "trial-start"); code != 2 || !strings.Contains(err, "confirm-15-days") {
		t.Fatal(code, err)
	}
}

func TestTrialTimerFailureAndStopOwnership(t *testing.T) {
	for _, manual := range []bool{false, true} {
		c, p, now := trialFixture(t)
		beginTrial(t, c, p, now)
		p.on = true
		trialTick(t, c, now, 0, false)
		p.badTimers = true
		if manual {
			p.on = false
			if err := c.stop(t.Context()); err != nil {
				t.Fatal(err)
			}
		}
		for range 3 {
			trialTick(t, c, now, 0, false)
		}
		if len(p.writes) != 1 || c.state.Phase != store.Finished {
			t.Fatal("unexpected switch", p.writes, c.state)
		}
	}
}

func TestTrialNoHeatFromCachedDecision(t *testing.T) {
	c, p, now := trialFixture(t)
	beginTrial(t, c, p, now)
	*now = now.Add(2 * time.Minute)
	temp := 50.0
	if err := c.step(t.Context(), &engine.Decision{At: *now, On: true, TankC: &temp}); err != nil {
		t.Fatal(err)
	}
	if len(p.writes) != 1 || c.state.Note != "gap" {
		t.Fatalf("expired sample must suspend: %+v", c.state)
	}
}

func TestTrialConfirmationReachesConfig(t *testing.T) {
	path := filepath.Join(t.TempDir(), "missing.json")
	if code, _, err := runCLI(t, "trial-start", "-confirm-15-days", "-config", path); code != 1 || !strings.Contains(err, "missing.json") {
		t.Fatal(code, err)
	}
}
