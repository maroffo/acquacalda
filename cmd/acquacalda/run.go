// ABOUTME: The run command: collector of plug samples, evaluator every 5 minutes, local API, graceful shutdown
// ABOUTME: Only a persisted one-shot trial receives a separate relay controller.

package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os/signal"
	"path/filepath"
	"sync"
	"syscall"
	"time"

	"github.com/maroffo/acquacalda/internal/api"
	"github.com/maroffo/acquacalda/internal/config"
	"github.com/maroffo/acquacalda/internal/engine"
	"github.com/maroffo/acquacalda/internal/meross"
	"github.com/maroffo/acquacalda/internal/store"
)

const (
	evaluateEvery  = 5 * time.Minute
	evaluateWindow = 7 * 24 * time.Hour
	shutdownWait   = 10 * time.Second
)

func cmdRun(ctx context.Context, e env, args []string) error {
	fs, cfgPath := newFlags("run", e)
	if err := parse(fs, args); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return usageError{fmt.Errorf("argomenti inattesi: %v", fs.Args())}
	}
	cfg, err := config.Load(*cfgPath)
	if err != nil {
		return err
	}
	if cfg.Mode != config.ModeDryRun {
		return fmt.Errorf("modalità %q non disponibile: il controllo permanente è disabilitato, imposta \"mode\": %q",
			cfg.Mode, config.ModeDryRun)
	}

	st, err := store.Open(cfg.Database)
	if err != nil {
		return err
	}
	defer func() { _ = st.Close() }()
	var weather api.Weather
	if r := openTermometri(cfg, e); r != nil {
		defer func() { _ = r.Close() }()
		weather = r
	}
	key, err := meross.LoadKey(ctx, cfg.Plug.KeychainService)
	if err != nil {
		return err
	}
	token, err := api.LoadToken(filepath.Dir(*cfgPath))
	if err != nil {
		return err
	}
	trial, err := st.Trial(ctx)
	if err != nil {
		return err
	}
	ln, err := net.Listen("tcp", cfg.Listen)
	if err != nil {
		return fmt.Errorf("API: %w", err)
	}

	ctx, stop := signal.NotifyContext(ctx, syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	log := slog.New(slog.NewTextHandler(e.stderr, nil))
	log.Info("acquacalda", "prova", trial.Phase, "api", "http://"+ln.Addr().String(), "poll", cfg.Plug.PollInterval)
	svc := newService(cfg, st, weather, key, e, log)
	svc.apiToken = token
	if trial.Phase != "" {
		svc.trial = &trialController{state: trial, cfg: cfg, db: st, now: e.now, loc: e.loc, log: log}
		if trial.Phase != store.Finished {
			svc.trial.plug = meross.New(cfg.Plug.Host, key, cfg.Plug.Timeout)
		}
	}
	return svc.serve(ctx, ln)
}

// newService builds the dry-run service. The plug it holds is read-only: the client that could
// switch it is wrapped and never escapes.
func newService(cfg config.Config, st *store.Store, weather api.Weather, key string, e env, log *slog.Logger) *service {
	return &service{
		cfg:       cfg,
		store:     st,
		weather:   weather,
		plug:      readOnlyPlug{c: meross.New(cfg.Plug.Host, key, cfg.Plug.Timeout)},
		log:       log,
		now:       e.now,
		loc:       e.loc,
		pollEvery: cfg.Plug.PollInterval,
		evalEvery: evaluateEvery,
		window:    evaluateWindow,
	}
}

// readOnlyPlug exposes only the reading methods of the client. The dry run holds no value
// that can switch the plug, not even through a type assertion to meross.Switcher.
type readOnlyPlug struct{ c *meross.Client }

func (p readOnlyPlug) State(ctx context.Context) (bool, error) { return p.c.State(ctx) }

func (p readOnlyPlug) Electricity(ctx context.Context) (meross.Reading, error) {
	return p.c.Electricity(ctx)
}

// service is the dry-run service: collector, evaluator and API over one store.
type service struct {
	trial     *trialController
	apiToken  string
	cfg       config.Config
	store     *store.Store
	weather   api.Weather // nil without termometri
	plug      meross.Reader
	log       *slog.Logger
	now       func() time.Time
	loc       *time.Location
	pollEvery time.Duration // collector period; run sets it to cfg.Plug.PollInterval
	evalEvery time.Duration
	window    time.Duration
}

// serve runs until ctx is done or the API server fails, then shuts everything down.
func (s *service) serve(ctx context.Context, ln net.Listener) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	cache := &engine.Cache{}
	kick := make(chan struct{}, 1)
	opts := api.Options{
		Token:    s.apiToken,
		Config:   s.cfg,
		Store:    s.store,
		Weather:  s.weather,
		Cache:    cache,
		Now:      s.now,
		Location: s.loc,
		Changed: func() {
			select {
			case kick <- struct{}{}:
			default:
			}
		},
		Log: s.log,
	}
	if s.trial != nil {
		opts.Trial = s.trial.snapshot
		opts.StopTrial = s.trial.stop
	}
	srv := api.New(opts).HTTPServer()

	// The first evaluation waits for the collector's first read, so that after a downtime it
	// does not judge the decision on the old samples alone.
	firstRead := make(chan struct{})
	meterChanged := make(chan struct{}, 1)
	var wg sync.WaitGroup
	wg.Go(func() { s.collect(ctx, firstRead, meterChanged) })
	wg.Go(func() { s.evaluate(ctx, cache, kick, firstRead, meterChanged) })
	served := make(chan error, 1)
	go func() { served <- srv.Serve(ln) }()

	var err error
	select {
	case <-ctx.Done():
	case err = <-served:
		err = fmt.Errorf("API: %w", err)
		cancel()
	}
	shutdownCtx, done := context.WithTimeout(context.WithoutCancel(ctx), shutdownWait)
	defer done()
	if serr := srv.Shutdown(shutdownCtx); serr != nil && !errors.Is(serr, http.ErrServerClosed) {
		err = errors.Join(err, fmt.Errorf("API shutdown: %w", serr))
	}
	wg.Wait()
	s.log.Info("acquacalda fermato")
	return err
}

// collect stores one sample now and then one every poll interval. It closes firstRead after
// the first attempt, successful or not.
func (s *service) collect(ctx context.Context, firstRead, changed chan<- struct{}) {
	t := time.NewTicker(s.pollEvery)
	defer t.Stop()
	last, ok := s.sample(ctx)
	stale := false
	if !ok {
		// The initial evaluation can still use a recent stored sample. Track
		// its expiry even if the collector has never seen a successful read.
		var err error
		last, ok, err = s.store.LatestSample(ctx)
		if err != nil {
			s.fail(ctx, s.now(), "lettura dell’ultimo campione", err)
		}
		stale = !ok || s.now().Sub(last.At) > 3*s.cfg.Plug.PollInterval
	}
	close(firstRead)
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		x, ok := s.sample(ctx)
		if ok {
			if (s.trial == nil || s.trial.snapshot().Phase == store.Finished) && !stale && x.On == last.On && (x.PowerW > engine.CycleThresholdW) == (last.PowerW > engine.CycleThresholdW) && x.At.Sub(last.At) <= engine.MaxSampleGap {
				last = x
				continue
			}
			last, stale = x, false
		} else {
			if stale || s.now().Sub(last.At) <= 3*s.cfg.Plug.PollInterval {
				continue
			}
			stale = true
		}
		// Update the running estimate on transitions without re-running history.
		select {
		case changed <- struct{}{}:
		default:
		}
	}
}

func (s *service) sample(ctx context.Context) (store.Sample, bool) {
	at := s.now()
	on, err := s.plug.State(ctx)
	var r meross.Reading
	if err == nil {
		r, err = s.plug.Electricity(ctx)
	}
	if err != nil {
		s.fail(ctx, at, "lettura della presa", err)
		return store.Sample{}, false
	}
	v, c := r.VoltageV, r.CurrentA
	x := store.Sample{At: at, On: on, PowerW: r.PowerW, VoltageV: &v, CurrentA: &c}
	if err := s.store.InsertSample(ctx, x); err != nil {
		s.fail(ctx, at, "salvataggio del campione", err)
		return store.Sample{}, false
	}
	return x, true
}

// Meter transitions refresh the decision immediately. Timers and API changes
// also refresh the heavier historical report.
func (s *service) evaluate(ctx context.Context, cache *engine.Cache, kick, firstRead, changed <-chan struct{}) {
	select {
	case <-ctx.Done():
		return
	case <-firstRead:
	}
	d := engine.Deps{Config: s.cfg, Store: s.store, Location: s.loc}
	if s.weather != nil {
		d.Outdoor = s.weather
	}
	t := time.NewTicker(s.evalEvery)
	defer t.Stop()
	report := true
	for {
		now := s.now()
		s.evaluateControl(ctx, cache, d, now)
		if report {
			res, err := engine.Evaluate(ctx, d, now.Add(-s.window), now.Add(time.Second), now, nil)
			if err != nil {
				s.fail(ctx, now, "valutazione", err)
			} else {
				cache.Set(res)
				for _, w := range res.Warnings {
					s.log.Warn(w)
				}
			}
		}
		// Expire reservations even between regular evaluations.
		var boundary <-chan time.Time
		if dec := cache.Current(); dec != nil && !dec.ExtraBoundary.IsZero() {
			boundary = time.After(dec.ExtraBoundary.Sub(s.now()))
		}
		var expiry <-chan time.Time
		if s.trial != nil {
			if tr := s.trial.snapshot(); tr.Phase == store.Active {
				expiry = time.After(max(time.Second, tr.End().Sub(s.now())))
			}
		}
		report = true
		select {
		case <-expiry:
			report = false
		case <-ctx.Done():
			return
		case <-t.C:
		case <-kick:
		case <-boundary:
		case <-changed:
			report = false
		}
	}
}

// Save before publishing. Failed or stale decisions cannot authorize simulated heat.
func (s *service) updateCurrent(ctx context.Context, cache *engine.Cache, d engine.Deps, now time.Time) {
	prior, err := s.store.LatestEstimate(ctx)
	if err != nil {
		cache.SetCurrent(nil)
		s.fail(ctx, now, "lettura della stima", err)
		return
	}
	// Anchor the first live estimate to the verified physical cutoff. Never
	// use heat previously credited to the simulated tank to switch the relay.
	if d.Config.Mode == config.ModeLive && !prior.At.After(s.trial.snapshot().Started) && !prior.MeterCutoff.IsZero() {
		prior.At, prior.LastCutoff = prior.MeterCutoff, prior.MeterCutoff
		prior.TankC, prior.On = d.Config.Tank.CutoffC, false
		prior.AppliedWh, prior.AppliedLiters = 0, 0
	}
	dec, next, err := engine.Current(ctx, d, now.Add(-s.window), now, prior, s.evalEvery)
	if err != nil {
		cache.SetCurrent(nil)
		s.fail(ctx, now, "stima corrente", err)
		return
	}
	if dec != nil && dec.Stale {
		s.log.Error("decisione non salvata: i campioni della presa si sono fermati", "adesso", now)
	} else if dec != nil {
		err = s.store.InsertDecision(ctx, store.Decision{
			At: dec.At, Mode: string(d.Config.Mode), DesiredOn: dec.On, Reason: dec.Reason,
			TankC: dec.TankC, RequiredC: dec.RequiredC, Showers: dec.Showers, Floor: &dec.Need, Estimate: &next,
		})
		if err != nil {
			cache.SetCurrent(nil)
			s.fail(ctx, now, "salvataggio della decisione", err)
			return
		}
	}
	cache.SetCurrent(dec)
}

// fail logs an error and records it in the store, except while shutting down.
func (s *service) fail(ctx context.Context, at time.Time, what string, err error) {
	if ctx.Err() != nil {
		return
	}
	msg := what + ": " + err.Error()
	s.log.Warn(msg)
	if err := s.store.LogError(ctx, at, msg); err != nil {
		s.log.Error("registro degli errori", "err", err)
	}
}

func (s *service) evaluateControl(ctx context.Context, cache *engine.Cache, d engine.Deps, now time.Time) {
	if s.trial != nil && s.trial.snapshot().Phase == store.Active {
		d.Config.Mode = config.ModeLive
	}
	s.updateCurrent(ctx, cache, d, now)
	if s.trial != nil {
		if err := s.trial.step(ctx, cache.Current()); err != nil {
			s.fail(ctx, now, "controllo della prova", err)
		}
	}
}
