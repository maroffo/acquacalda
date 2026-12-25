// ABOUTME: Bounded opt-in control of the relay, separate from the dry-run reader.
// ABOUTME: Journals commands before dispatch and reads back the relay after every switch.

package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/maroffo/acquacalda/internal/config"
	"github.com/maroffo/acquacalda/internal/engine"
	"github.com/maroffo/acquacalda/internal/meross"
	"github.com/maroffo/acquacalda/internal/policy"
	"github.com/maroffo/acquacalda/internal/store"
)

type trialPlug interface {
	meross.Switcher
	State(context.Context) (bool, error)
	VerifyTimers(context.Context, []int, *time.Location) error
}

type trialController struct {
	mu    sync.Mutex
	state store.Trial
	db    *store.Store
	plug  trialPlug
	cfg   config.Config
	loc   *time.Location
	now   func() time.Time
	log   *slog.Logger
}

func verifyRecovery(ctx context.Context, p trialPlug, cfg config.Config, loc *time.Location) error {
	var minutes []int
	for _, tm := range cfg.Schedule.FailsafeTimers {
		minutes = append(minutes, tm.Hour*60+tm.Minute)
	}
	if len(minutes) != 4 {
		return errors.New("servono quattro timer di protezione")
	}
	bound, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	return p.VerifyTimers(bound, minutes, loc)
}

// Arming is local only. Neither a config change nor an HTTP request can start a trial.
func cmdTrial(ctx context.Context, e env, args []string) error {
	fs, path := newFlags("trial-start", e)
	consent := fs.Bool("confirm-15-days", false, "autorizza comandi reali per 15 giorni")
	if err := parse(fs, args); err != nil {
		return err
	}
	if !*consent || fs.NArg() != 0 {
		return usageError{errors.New("richiesta conferma esplicita con -confirm-15-days")}
	}
	cfg, err := config.Load(*path)
	if err != nil {
		return err
	}
	if cfg.Mode != config.ModeDryRun {
		return errors.New("mantieni dry-run come modalità di base")
	}
	key, err := meross.LoadKey(ctx, cfg.Plug.KeychainService)
	if err != nil {
		return err
	}
	p := meross.New(cfg.Plug.Host, key, cfg.Plug.Timeout)
	if err := verifyRecovery(ctx, p, cfg, e.loc); err != nil {
		return fmt.Errorf("verifica timer: %w", err)
	}
	if on, err := p.State(ctx); err != nil || !on {
		return errors.New("presa non confermata accesa")
	}
	st, err := store.Open(cfg.Database)
	if err != nil {
		return err
	}
	defer func() { _ = st.Close() }()
	if err := st.ArmTrial(ctx, e.now()); err != nil {
		return fmt.Errorf("prova già richiesta o archivio non disponibile: %w", err)
	}
	_, _ = fmt.Fprintln(e.stdout, "Prova autorizzata. Riavvia il servizio per attendere lo stacco del termostato.")
	return nil
}

func (c *trialController) snapshot() store.Trial {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.state
}

func (c *trialController) save(ctx context.Context, x store.Trial) error {
	if c.state == x {
		return nil
	}
	if err := c.db.SaveTrial(ctx, x); err != nil {
		return err
	}
	c.state = x
	c.log.Info("prova", "fase", x.Phase, "stato", x.Note, "spenta_dal_servizio", x.Off, "in_verifica", x.Pending)
	return nil
}

func (c *trialController) stop(ctx context.Context) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	x := c.state
	if x.Phase == store.Finished {
		return nil
	}
	x.Phase, x.Note = store.Returning, "stop"
	return c.save(ctx, x)
}

func cleanCutoff(s []store.Sample, since time.Time, gap time.Duration) bool {
	if len(s) < 4 {
		return false
	}
	s = s[len(s)-4:]
	if !s[2].At.After(since) {
		return false
	}
	for i, sample := range s {
		if !sample.On || (sample.PowerW > engine.CycleThresholdW) != (i < 2) || i > 0 && sample.At.Sub(s[i-1].At) > gap {
			return false
		}
	}
	return true
}

func (c *trialController) step(ctx context.Context, d *engine.Decision) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	now, x := c.now(), c.state
	if x.Phase == store.Finished {
		return nil
	}
	if now.Before(x.Requested) || (!x.Started.IsZero() && (now.Before(x.Started) || !now.Before(x.End()))) {
		x.Phase, x.Note = store.Returning, "expired"
	}
	if x.Pending {
		x.Phase, x.Note = store.Returning, "unconfirmed"
	}
	if x.Phase == store.Returning {
		return c.restore(ctx, x)
	}
	if x.Phase == store.Waiting && now.Sub(x.Requested) >= 24*time.Hour {
		x.Phase, x.Note = store.Finished, "no_cutoff"
		return c.save(ctx, x)
	}
	gap := min(engine.MaxSampleGap, 3*c.cfg.Plug.PollInterval)
	samples, err := c.db.Samples(ctx, now.Add(-4*gap), now.Add(time.Second))
	if err != nil {
		return err
	}
	if len(samples) == 0 || d == nil || d.TankC == nil || d.Stale || now.Sub(d.At) > gap || d.At.After(now) {
		x.Note = "gap"
		return c.save(ctx, x)
	}
	last := samples[len(samples)-1]
	if now.Sub(last.At) > gap || last.At.After(now) {
		x.Note = "gap"
		return c.save(ctx, x)
	}
	if !last.At.After(x.Changed) || last.At.After(d.At) {
		return nil
	}
	if !last.On && !x.Off {
		x.Phase, x.Note = store.Finished, "manual_off"
		return c.save(ctx, x)
	}
	if len(samples) < 2 || last.At.Sub(samples[len(samples)-2].At) > gap || last.PowerW < 0 || (!last.On && last.PowerW > engine.CycleThresholdW) {
		x.Note = "gap"
		return c.save(ctx, x)
	}
	if x.Phase == store.Waiting || x.Note == "gap" {
		if last.On && x.Off {
			x.Off = false
			if err := c.save(ctx, x); err != nil {
				return err
			}
		}
		if !cleanCutoff(samples, x.Requested, gap) || !d.MeterCutoff.Equal(samples[len(samples)-2].At) {
			return nil
		}
		if err := verifyRecovery(ctx, c.plug, c.cfg, c.loc); err != nil {
			if x.Phase == store.Active {
				x.Phase = store.Returning
			}
			x.Note = "timers"
			return c.save(ctx, x)
		}
		if x.Started.IsZero() {
			x.Started = now.Truncate(time.Second)
		}
		x.Phase, x.Note, x.Off = store.Active, "", false
		return c.save(ctx, x)
	}
	if x.Phase != store.Active {
		return errors.New("stato prova non valido")
	}
	if last.On && x.Off {
		if policy.ClassifyOn(engine.Params(c.cfg, c.loc), last.At) == policy.SourceManual {
			if err := c.db.AddOverride(ctx, last.At, last.At.Add(c.cfg.Schedule.ManualOverride), "relay"); err != nil {
				return err
			}
		}
		x.Off, x.Changed = false, last.At
		return c.save(ctx, x)
	}
	if last.On == d.On || now.Sub(x.Changed) < time.Minute {
		return nil
	}
	if !d.On {
		if x.End().Sub(now) < time.Minute {
			return nil
		}
		if err := verifyRecovery(ctx, c.plug, c.cfg, c.loc); err != nil {
			x.Phase, x.Note = store.Returning, "timers"
			return c.restore(ctx, x)
		}
	}
	// Recheck the relay after any slow timer reads. Never reverse an external change.
	actual, err := c.plug.State(ctx)
	if err != nil || actual != last.On || ctx.Err() != nil {
		return nil
	}
	now = c.now()
	if now.Sub(last.At) > gap || !now.Before(x.End()) || now.Before(x.Started) {
		return nil
	}
	return c.set(ctx, x, d.On)
}

// restore never energizes a relay switched off outside the controller.
func (c *trialController) restore(ctx context.Context, x store.Trial) error {
	if err := c.save(ctx, x); err != nil {
		return err
	}
	on, err := c.plug.State(ctx)
	if err != nil {
		return err
	}
	if !on && x.Off {
		// Resolve an ambiguous OFF with a new read. Never retry an ambiguous ON.
		return c.set(ctx, x, true)
	}
	if !on {
		x.Note = "check_relay"
	}
	x.Phase, x.Off, x.Pending = store.Finished, false, false
	return c.save(ctx, x)
}

func (c *trialController) set(ctx context.Context, x store.Trial, on bool) error {
	x.Pending, x.Off, x.Changed = true, !on, c.now().Truncate(time.Second)
	if err := c.save(ctx, x); err != nil {
		return err
	}
	sendErr := c.plug.SetOn(ctx, on)
	actual, err := c.plug.State(ctx)
	if err != nil || sendErr != nil || actual != on {
		x.Phase, x.Note = store.Returning, "unconfirmed"
		return c.save(ctx, x)
	}
	x.Pending = false
	if x.Phase == store.Returning {
		x.Phase = store.Finished
	}
	return c.save(ctx, x)
}
