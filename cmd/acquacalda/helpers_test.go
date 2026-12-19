// ABOUTME: Shared fixtures for the command tests: config files, temporary stores and synthetic samples
// ABOUTME: Every value is fake: no real hosts, sensor ids, names or household hours

package main

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/maroffo/acquacalda/internal/config"
	"github.com/maroffo/acquacalda/internal/store"
)

// monday is a Monday at midnight UTC; the command tests run the schedule in UTC.
var monday = time.Date(2030, 1, 7, 0, 0, 0, 0, time.UTC)

func hm(day, h, m int) time.Time {
	return monday.AddDate(0, 0, day).Add(time.Duration(h)*time.Hour + time.Duration(m)*time.Minute)
}

// writeConfig writes a valid configuration file in dir and returns its path and the database path.
func writeConfig(t *testing.T, dir string, mode config.Mode) (cfgPath, dbPath string) {
	t.Helper()
	dbPath = filepath.Join(dir, "data", "acquacalda.sqlite")
	cfgPath = filepath.Join(dir, "config.json")
	body := fmt.Sprintf(`{
  "mode": %q,
  "listen": "127.0.0.1:8765",
  "database": %q,
  "plug": {"host": "plug.invalid", "keychain_service": "acquacalda-test-not-in-keychain", "poll_seconds": 30, "timeout_seconds": 5},
  "termometri": {"database": %q, "outdoor_sensor_id": "outdoor-test", "fallback_inlet_c": 10},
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
}`, mode, dbPath, filepath.Join(dir, "missing-termometri.sqlite"))
	if err := os.WriteFile(cfgPath, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return cfgPath, dbPath
}

func openStore(t *testing.T, path string) *store.Store {
	t.Helper()
	st, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

func insertSamples(t *testing.T, path string, samples []store.Sample) {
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

// runCLI runs the command line with UTC as the local wall clock and returns exit code, stdout, stderr.
func runCLI(t *testing.T, args ...string) (int, string, string) {
	t.Helper()
	var out, errOut bytes.Buffer
	code := cli(t.Context(), env{stdout: &out, stderr: &errOut, loc: time.UTC, now: func() time.Time { return hm(3, 0, 0) }}, args)
	return code, out.String(), errOut.String()
}
