// ABOUTME: End-to-end test: builds the acquacalda binary and runs replay on fixture databases, as a user would
// ABOUTME: Two synthetic always-on days with a designed cold shower; no network, no Keychain, UTC wall clock

//go:build e2e

package e2e

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/maroffo/acquacalda/internal/cycles"
	"github.com/maroffo/acquacalda/internal/engine"
	"github.com/maroffo/acquacalda/internal/schedule"
	"github.com/maroffo/acquacalda/internal/store"
	"github.com/maroffo/acquacalda/internal/synth"
)

const outdoorSensor = "e2e-outdoor-sensor-0000"

// monday is a Monday at midnight UTC; the binary runs with TZ=UTC.
var monday = time.Date(2030, 1, 7, 0, 0, 0, 0, time.UTC)

func hm(day, h, m int) time.Time {
	return monday.AddDate(0, 0, day).Add(time.Duration(h)*time.Hour + time.Duration(m)*time.Minute)
}

// scenario: two days with the plug always on. Monday 07:00 two showers drain the tank; the day
// window (08:00-16:20 on weekdays) needs nothing, so the shadow tank only preheats back to its
// two-shower minimum; a big draw at 16:23, right after the window ends, is more than that
// minimum holds: a cold shower. Tuesday 07:30 is one long shower on a ready tank. Ten minutes
// without data on Tuesday at noon make a gap from the cutoff before them to the one after: the
// draws in it are not seen one by one, only their total, which the shadow takes at the gap start.
func scenario() synth.Scenario {
	sc := synth.Default(monday, monday.AddDate(0, 0, 2))
	sc.Draws = []cycles.Draw{
		{At: hm(0, 7, 0), EnergyWh: 3000},
		{At: hm(0, 16, 23), EnergyWh: 5500},
		{At: hm(1, 7, 30), EnergyWh: 2400},
	}
	sc.Holes = []schedule.Interval{{Start: hm(1, 12, 0), End: hm(1, 12, 10)}}
	return sc
}

func buildBinary(t *testing.T) string {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "acquacalda")
	cmd := exec.CommandContext(t.Context(), "go", "build", "-o", bin, "./cmd/acquacalda")
	cmd.Dir = ".." // the module root
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}
	return bin
}

func writeStore(t *testing.T, path string, samples []store.Sample) {
	t.Helper()
	st, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	for _, x := range samples {
		if err := st.InsertSample(t.Context(), x); err != nil {
			t.Fatal(err)
		}
	}
}

// writeTermometri creates a database with the schema of the termometri app: the outdoor
// sensor at 10 °C every 10 minutes, an indoor sensor that must be ignored, and hourly weather.
func writeTermometri(t *testing.T, path string) {
	t.Helper()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	ctx := t.Context()
	if _, err := db.ExecContext(ctx, `
		CREATE TABLE sensor_readings (
			sensor_id TEXT NOT NULL,
			recorded_at REAL NOT NULL,
			temperature REAL NOT NULL,
			humidity INTEGER NOT NULL,
			battery_voltage REAL NOT NULL,
			PRIMARY KEY (sensor_id, recorded_at)
		) WITHOUT ROWID;
		CREATE TABLE weather_hours (
			hour REAL NOT NULL PRIMARY KEY,
			latitude REAL NOT NULL,
			longitude REAL NOT NULL,
			temperature REAL NOT NULL,
			humidity REAL NOT NULL,
			cloud_cover REAL,
			wind_speed REAL,
			precipitation REAL,
			fetched_at REAL NOT NULL,
			uv_index REAL
		) WITHOUT ROWID;`); err != nil {
		t.Fatal(err)
	}
	unix := func(t time.Time) float64 { return float64(t.UnixNano()) / 1e9 }
	for at := monday.Add(-3 * time.Hour); at.Before(monday.AddDate(0, 0, 3)); at = at.Add(10 * time.Minute) {
		if _, err := db.ExecContext(ctx, `INSERT INTO sensor_readings VALUES (?, ?, 10, 60, 2.9), ('e2e-indoor-sensor', ?, 21, 45, 2.9)`,
			outdoorSensor, unix(at), unix(at)); err != nil {
			t.Fatal(err)
		}
		if at.Minute() == 0 {
			if _, err := db.ExecContext(ctx, `INSERT INTO weather_hours VALUES (?, 0, 0, 10, 80, 0.5, 2, 0, ?, 0)`, unix(at), unix(at)); err != nil {
				t.Fatal(err)
			}
		}
	}
}

func writeConfig(t *testing.T, dir, dbPath, termometriPath string) string {
	t.Helper()
	path := filepath.Join(dir, "config.json")
	body := fmt.Sprintf(`{
  "mode": "dry-run",
  "listen": "127.0.0.1:8765",
  "database": %q,
  "plug": {"host": "plug.invalid", "keychain_service": "acquacalda-e2e-not-in-keychain", "poll_seconds": 30, "timeout_seconds": 5},
  "termometri": {"database": %q, "outdoor_sensor_id": %q, "fallback_inlet_c": 5},
  "tank": {"liters": 80, "heater_w": 1240, "cutoff_c": 90, "ambient_c": 18, "loss_w_at_cutoff": 60, "usable_fraction": 0.85, "thermostat_band_k": 3},
  "shower": {"liters": 65, "mix_c": 38, "min_useful_c": 40, "base_count": 2},
  "schedule": {
    "night": {"start": "23:00", "end": "06:00"},
    "day": {"start": "08:00", "end": "16:20", "weekdays": ["mon", "tue", "wed", "thu", "fri"]},
    "weekly_full_charge": {"weekday": "sun", "start": "15:00", "max_hours": 8},
    "failsafe_timers": ["05:00", "20:30"],
    "failsafe_tolerance_minutes": 3,
    "manual_override_minutes": 120,
    "hysteresis_k": 3,
    "preheat_margin_minutes": 10,
    "horizon_hours": 24
  },
  "calendar": {"vacation_title": "Vacanza", "training_keywords": ["Allenamento"], "people": ["Persona1"]},
  "tariff_eur_per_kwh": 0.30
}`, dbPath, termometriPath, outdoorSensor)
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

type fixture struct {
	bin, cfg, home string
}

func newFixture(t *testing.T) fixture {
	t.Helper()
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "acquacalda.sqlite")
	termometriPath := filepath.Join(dir, "history.sqlite")
	writeStore(t, dbPath, scenario().Samples())
	writeTermometri(t, termometriPath)
	home := filepath.Join(dir, "home")
	if err := os.Mkdir(home, 0o700); err != nil {
		t.Fatal(err)
	}
	return fixture{bin: buildBinary(t), cfg: writeConfig(t, dir, dbPath, termometriPath), home: home}
}

func (f fixture) run(t *testing.T, args ...string) (stdout, stderr string) {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), f.bin, args...)
	cmd.Env = []string{"TZ=UTC", "HOME=" + f.home, "PATH=" + os.Getenv("PATH")}
	var out, errOut bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errOut
	if err := cmd.Run(); err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			t.Fatalf("%v exited with %d\nstderr: %s", args, exit.ExitCode(), errOut.String())
		}
		t.Fatalf("%v: %v", args, err)
	}
	return out.String(), errOut.String()
}

func near(a, b time.Time, tol time.Duration) bool { return a.Sub(b).Abs() <= tol }

func TestReplayJSON(t *testing.T) {
	f := newFixture(t)
	stdout, stderr := f.run(t, "replay", "-config", f.cfg, "-json")
	if stderr != "" {
		t.Errorf("stderr %q, want nothing (termometri is available)", stderr)
	}
	var res engine.Result
	if err := json.Unmarshal([]byte(stdout), &res); err != nil {
		t.Fatalf("stdout is not a Result: %v\n%s", err, stdout)
	}
	if !res.EnoughData || len(res.Warnings) != 0 {
		t.Fatalf("enough data %v, warnings %v, message %q", res.EnoughData, res.Warnings, res.Message)
	}
	if !res.From.Equal(monday) || !res.DataEnd.Equal(monday.AddDate(0, 0, 2).Add(-30*time.Second)) {
		t.Errorf("period from %v, data end %v; want the whole fixture", res.From, res.DataEnd)
	}

	// Loss cycles every few hours, plus the three draw cycles, all ended by the cutoff.
	if len(res.Cycles) < 8 {
		t.Errorf("%d cycles, want loss cycles and draw cycles over two days", len(res.Cycles))
	}
	sc := scenario()
	if len(res.Draws) != len(sc.Draws) {
		t.Fatalf("draws %+v, want the %d planned ones", res.Draws, len(sc.Draws))
	}
	for i, want := range sc.Draws {
		if d := res.Draws[i]; !near(d.At, want.At, 5*time.Minute) || d.KWh < 0.85*want.EnergyWh/1000 || d.KWh > 1.15*want.EnergyWh/1000 {
			t.Errorf("draw %d = %+v, want about %.1f kWh near %v", i, d, want.EnergyWh/1000, want.At)
		}
	}
	if len(res.Gaps) != 1 || !res.Gaps[0].Start.Before(hm(1, 12, 0)) || !res.Gaps[0].End.After(hm(1, 12, 10)) {
		t.Errorf("gaps %+v, want one covering Tuesday 12:00-12:10", res.Gaps)
	}

	if len(res.Shadows) != 3 {
		t.Fatalf("%d shadows, want the three usable fractions", len(res.Shadows))
	}
	i := slices.IndexFunc(res.Shadows, func(s engine.Shadow) bool { return s.Primary })
	if i < 0 || res.Shadows[i].UsableFraction != 0.85 {
		t.Fatalf("no primary shadow at the configured fraction: %+v", res.Shadows)
	}
	primary := res.Shadows[i]
	if !slices.ContainsFunc(primary.ColdShowers, func(c engine.ColdShower) bool { return near(c.At, hm(0, 16, 23), 5*time.Minute) }) {
		t.Errorf("cold showers %+v, want the one right after the day window", primary.ColdShowers)
	}
	if slices.ContainsFunc(primary.ColdShowers, func(c engine.ColdShower) bool { return near(c.At, hm(1, 7, 30), 5*time.Minute) }) {
		t.Errorf("cold showers %+v: the Tuesday morning shower should find a ready tank", primary.ColdShowers)
	}
	if primary.KWh <= 0 || res.Real.KWh <= primary.KWh {
		t.Errorf("real %.2f kWh, shadow %.2f kWh: the shadow should heat less", res.Real.KWh, primary.KWh)
	}
	if d := res.Decision; d == nil || d.InletC == nil || *d.InletC != 10 {
		t.Errorf("decision %+v, want the inlet from the termometri outdoor sensor (10 °C, not the 5 °C fallback)", res.Decision)
	}
}

func TestReplayText(t *testing.T) {
	f := newFixture(t)
	stdout, _ := f.run(t, "replay", "-config", f.cfg, "-from", "2030-01-07", "-to", "2030-01-08")
	t.Logf("replay output:\n%s", stdout)
	for _, want := range []string{
		"Periodo simulato: dal lun 07/01/2030",
		"Non simulato (prima del primo stacco del termostato): dal lun 07/01/2030 00:00",
		"Prelievi stimati: 3",
		"Energia vera (misurata dalla presa, per verificare il modello): ",
		"Sempre acceso simulato (stesso modello, stessi prelievi): ",
		"Banda del termostato: configurata 3,0 K, stimata dai cicli di sole dispersioni ",
		"Errore del modello (energia vera meno sempre acceso simulato, a parità di serbatoio finale): ",
		"Frazione utile 0,85 (configurata):",
		"serbatoio alla fine: ombra ",
		"risparmio rispetto allo scaldabagno sempre acceso, simulato con lo stesso modello: ",
		"lun 07/01 16:2",
		"minuti con meno docce del richiesto",
		"Lacune nei dati (prelievi stimati in blocco o sconosciuti): 1",
	} {
		if !strings.Contains(stdout, want) {
			t.Errorf("output lacks %q", want)
		}
	}
}
