// ABOUTME: Tests for loading and validating the acquacalda configuration
// ABOUTME: Covers the example file, ~ expansion, clock and weekday parsing, and field-named errors

package config

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const validJSON = `{
  "mode": "dry-run",
  "listen": "127.0.0.1:8765",
  "database": "~/Library/Application Support/acquacalda/acquacalda.sqlite",
  "plug": {"host": "plug.local", "keychain_service": "meross-local-key", "poll_seconds": 30, "timeout_seconds": 8},
  "termometri": {"database": "~/Library/Application Support/Termometri/history.sqlite", "outdoor_sensor_id": "00000000-0000-0000-0000-000000000000", "fallback_inlet_c": 5},
  "tank": {"liters": 80, "heater_w": 1240, "cutoff_c": 90, "ambient_c": 18, "loss_w_at_cutoff": 60, "usable_fraction": 0.85, "thermostat_band_k": 2.5},
  "shower": {"liters": 65, "mix_c": 38, "min_useful_c": 40, "base_count": 2},
  "schedule": {
    "night": {"start": "23:00", "end": "06:00"},
    "day": {"start": "08:00", "end": "18:00", "weekdays": ["mon","tue","wed","thu","fri"]},
    "weekly_full_charge": {"weekday": "sun", "start": "15:00", "max_hours": 8},
    "failsafe_timers": ["05:00", "12:00", "17:00", "20:00"],
    "failsafe_tolerance_minutes": 3,
    "manual_override_minutes": 120,
    "hysteresis_k": 3,
    "preheat_margin_minutes": 10,
    "horizon_hours": 24
  },
  "calendar": {"vacation_title": "Vacanza", "training_keywords": ["Allenamento"], "people": ["Persona1", "Persona2"]},
  "tariff_eur_per_kwh": 0.3325
}`

const testHome = "/home/tester"

// withField returns validJSON with the value at a dotted path replaced (or deleted when value is deleteField).
func withField(t *testing.T, path string, value any) []byte {
	t.Helper()
	var root map[string]any
	if err := json.Unmarshal([]byte(validJSON), &root); err != nil {
		t.Fatalf("unmarshal validJSON: %v", err)
	}
	keys := strings.Split(path, ".")
	node := root
	for _, k := range keys[:len(keys)-1] {
		next, ok := node[k].(map[string]any)
		if !ok {
			t.Fatalf("path %q: %q is not an object", path, k)
		}
		node = next
	}
	last := keys[len(keys)-1]
	if value == deleteField {
		delete(node, last)
	} else {
		node[last] = value
	}
	out, err := json.Marshal(root)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	return out
}

type deleteMarker struct{}

var deleteField = deleteMarker{}

func TestParseValid(t *testing.T) {
	cfg, err := parse([]byte(validJSON), testHome)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}

	checks := []struct {
		name string
		got  any
		want any
	}{
		{"mode", cfg.Mode, ModeDryRun},
		{"listen", cfg.Listen, "127.0.0.1:8765"},
		{"database", cfg.Database, testHome + "/Library/Application Support/acquacalda/acquacalda.sqlite"},
		{"plug.host", cfg.Plug.Host, "plug.local"},
		{"plug.keychain_service", cfg.Plug.KeychainService, "meross-local-key"},
		{"plug.poll", cfg.Plug.PollInterval, 30 * time.Second},
		{"plug.timeout", cfg.Plug.Timeout, 8 * time.Second},
		{"termometri.database", cfg.Termometri.Database, testHome + "/Library/Application Support/Termometri/history.sqlite"},
		{"termometri.outdoor_sensor_id", cfg.Termometri.OutdoorSensorID, "00000000-0000-0000-0000-000000000000"},
		{"termometri.fallback_inlet_c", cfg.Termometri.FallbackInletC, 5.0},
		{"tank.liters", cfg.Tank.Liters, 80.0},
		{"tank.heater_w", cfg.Tank.HeaterW, 1240.0},
		{"tank.cutoff_c", cfg.Tank.CutoffC, 90.0},
		{"tank.ambient_c", cfg.Tank.AmbientC, 18.0},
		{"tank.loss_w_at_cutoff", cfg.Tank.LossWAtCutoff, 60.0},
		{"tank.usable_fraction", cfg.Tank.UsableFraction, 0.85},
		{"tank.thermostat_band_k", cfg.Tank.ThermostatBandK, 2.5},
		{"shower.liters", cfg.Shower.Liters, 65.0},
		{"shower.mix_c", cfg.Shower.MixC, 38.0},
		{"shower.min_useful_c", cfg.Shower.MinUsefulC, 40.0},
		{"shower.base_count", cfg.Shower.BaseCount, 2},
		{"schedule.night.start", cfg.Schedule.Night.Start, Clock{Hour: 23}},
		{"schedule.night.end", cfg.Schedule.Night.End, Clock{Hour: 6}},
		{"schedule.day.start", cfg.Schedule.Day.Start, Clock{Hour: 8}},
		{"schedule.day.end", cfg.Schedule.Day.End, Clock{Hour: 18}},
		{"schedule.weekly_full_charge.weekday", cfg.Schedule.WeeklyFullCharge.Weekday, time.Sunday},
		{"schedule.weekly_full_charge.start", cfg.Schedule.WeeklyFullCharge.Start, Clock{Hour: 15}},
		{"schedule.weekly_full_charge.max", cfg.Schedule.WeeklyFullCharge.MaxDuration, 8 * time.Hour},
		{"schedule.failsafe_tolerance", cfg.Schedule.FailsafeTolerance, 3 * time.Minute},
		{"schedule.manual_override", cfg.Schedule.ManualOverride, 120 * time.Minute},
		{"schedule.hysteresis_k", cfg.Schedule.HysteresisK, 3.0},
		{"schedule.preheat_margin", cfg.Schedule.PreheatMargin, 10 * time.Minute},
		{"schedule.horizon", cfg.Schedule.Horizon, 24 * time.Hour},
		{"calendar.vacation_title", cfg.Calendar.VacationTitle, "Vacanza"},
		{"tariff_eur_per_kwh", cfg.TariffEURPerKWh, 0.3325},
	}
	for _, c := range checks {
		if c.got != c.want {
			t.Errorf("%s = %v, want %v", c.name, c.got, c.want)
		}
	}

	wantDays := []time.Weekday{time.Monday, time.Tuesday, time.Wednesday, time.Thursday, time.Friday}
	if !equalSlices(cfg.Schedule.Day.Weekdays, wantDays) {
		t.Errorf("schedule.day.weekdays = %v, want %v", cfg.Schedule.Day.Weekdays, wantDays)
	}
	wantTimers := []Clock{{Hour: 5}, {Hour: 12}, {Hour: 17}, {Hour: 20}}
	if !equalSlices(cfg.Schedule.FailsafeTimers, wantTimers) {
		t.Errorf("schedule.failsafe_timers = %v, want %v", cfg.Schedule.FailsafeTimers, wantTimers)
	}
	if !equalSlices(cfg.Calendar.TrainingKeywords, []string{"Allenamento"}) {
		t.Errorf("calendar.training_keywords = %v", cfg.Calendar.TrainingKeywords)
	}
	if !equalSlices(cfg.Calendar.People, []string{"Persona1", "Persona2"}) {
		t.Errorf("calendar.people = %v", cfg.Calendar.People)
	}
}

func equalSlices[T comparable](a, b []T) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func TestExampleFileIsValid(t *testing.T) {
	t.Setenv("HOME", testHome)
	cfg, err := Load(filepath.Join("..", "..", "config.example.json"))
	if err != nil {
		t.Fatalf("config.example.json must load: %v", err)
	}
	if cfg.Mode != ModeDryRun {
		t.Errorf("example mode = %q, want %q", cfg.Mode, ModeDryRun)
	}
	if !strings.HasPrefix(cfg.Database, testHome+"/") {
		t.Errorf("example database %q not expanded under HOME", cfg.Database)
	}
}

func TestLoadFromFile(t *testing.T) {
	t.Setenv("HOME", testHome)
	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path, []byte(validJSON), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Termometri.Database != testHome+"/Library/Application Support/Termometri/history.sqlite" {
		t.Errorf("termometri.database = %q", cfg.Termometri.Database)
	}
}

func TestLoadMissingFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "missing.json")
	_, err := Load(path)
	if err == nil {
		t.Fatal("Load of a missing file must fail")
	}
	if !errors.Is(err, os.ErrNotExist) {
		t.Errorf("error %v should wrap os.ErrNotExist", err)
	}
	if !strings.Contains(err.Error(), path) {
		t.Errorf("error %q should name the path", err)
	}
	// Review m11: tell the user, in Italian, where a configuration comes from.
	if !strings.Contains(err.Error(), "copia config.example.json") {
		t.Errorf("error %q should suggest copying config.example.json", err)
	}
}

func TestDefaultPath(t *testing.T) {
	t.Setenv("HOME", testHome)
	got, err := DefaultPath()
	if err != nil {
		t.Fatal(err)
	}
	want := testHome + "/Library/Application Support/acquacalda/config.json"
	if got != want {
		t.Errorf("DefaultPath = %q, want %q", got, want)
	}
}

func TestParseRejectsBadJSON(t *testing.T) {
	cases := map[string]string{
		"syntax":        `{"mode": `,
		"trailing data": validJSON + ` {}`,
		"wrong type":    strings.Replace(validJSON, `"poll_seconds": 30`, `"poll_seconds": "30"`, 1),
	}
	for name, data := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := parse([]byte(data), testHome); err == nil {
				t.Fatal("want error")
			}
		})
	}
}

func TestParseErrorsNameTheField(t *testing.T) {
	cases := []struct {
		name  string
		path  string
		value any
		field string
	}{
		{"unknown mode", "mode", "auto", "mode"},
		{"missing mode", "mode", deleteField, "mode"},
		{"listen all interfaces", "listen", "0.0.0.0:8765", "listen"},
		{"listen empty host", "listen", ":8765", "listen"},
		{"listen lan address", "listen", "192.0.2.10:8765", "listen"},
		{"listen hostname", "listen", "example.com:8765", "listen"},
		{"listen no port", "listen", "127.0.0.1", "listen"},
		{"listen port zero", "listen", "127.0.0.1:0", "listen"},
		{"listen port too big", "listen", "127.0.0.1:70000", "listen"},
		{"empty database", "database", "", "database"},
		{"relative database", "database", "acquacalda.sqlite", "database"},
		{"other user home", "database", "~other/acquacalda.sqlite", "database"},
		{"empty plug host", "plug.host", "", "plug.host"},
		{"empty keychain service", "plug.keychain_service", "", "plug.keychain_service"},
		{"zero poll", "plug.poll_seconds", 0, "plug.poll_seconds"},
		{"negative timeout", "plug.timeout_seconds", -1, "plug.timeout_seconds"},
		{"empty termometri database", "termometri.database", "", "termometri.database"},
		{"empty sensor id", "termometri.outdoor_sensor_id", "", "termometri.outdoor_sensor_id"},
		{"inlet above mix", "termometri.fallback_inlet_c", 40, "termometri.fallback_inlet_c"},
		{"inlet below zero", "termometri.fallback_inlet_c", -1, "termometri.fallback_inlet_c"},
		{"zero liters", "tank.liters", 0, "tank.liters"},
		{"zero heater", "tank.heater_w", 0, "tank.heater_w"},
		{"cutoff below ambient", "tank.cutoff_c", 10, "tank.cutoff_c"},
		{"zero loss", "tank.loss_w_at_cutoff", 0, "tank.loss_w_at_cutoff"},
		{"usable fraction above one", "tank.usable_fraction", 1.5, "tank.usable_fraction"},
		{"usable fraction zero", "tank.usable_fraction", 0, "tank.usable_fraction"},
		{"missing thermostat band", "tank.thermostat_band_k", deleteField, "tank.thermostat_band_k"},
		{"negative thermostat band", "tank.thermostat_band_k", -1, "tank.thermostat_band_k"},
		{"zero shower liters", "shower.liters", 0, "shower.liters"},
		{"zero mix", "shower.mix_c", 0, "shower.mix_c"},
		{"min useful below mix", "shower.min_useful_c", 30, "shower.min_useful_c"},
		{"min useful above cutoff", "shower.min_useful_c", 95, "shower.min_useful_c"},
		{"zero base count", "shower.base_count", 0, "shower.base_count"},
		{"bad night start", "schedule.night.start", "25:00", "schedule.night.start"},
		{"bad night end", "schedule.night.end", "6", "schedule.night.end"},
		{"empty night", "schedule.night.end", "23:00", "schedule.night"},
		{"bad day start", "schedule.day.start", "8:00", "schedule.day.start"},
		{"bad day weekday", "schedule.day.weekdays", []string{"mon", "xyz"}, "schedule.day.weekdays[1]"},
		{"no day weekdays", "schedule.day.weekdays", []string{}, "schedule.day.weekdays"},
		{"bad weekly weekday", "schedule.weekly_full_charge.weekday", "funday", "schedule.weekly_full_charge.weekday"},
		{"bad weekly start", "schedule.weekly_full_charge.start", "15:60", "schedule.weekly_full_charge.start"},
		{"zero weekly hours", "schedule.weekly_full_charge.max_hours", 0, "schedule.weekly_full_charge.max_hours"},
		{"bad failsafe timer", "schedule.failsafe_timers", []string{"05:00", "12:00", "5pm"}, "schedule.failsafe_timers[2]"},
		{"negative tolerance", "schedule.failsafe_tolerance_minutes", -1, "schedule.failsafe_tolerance_minutes"},
		{"zero manual override", "schedule.manual_override_minutes", 0, "schedule.manual_override_minutes"},
		{"negative hysteresis", "schedule.hysteresis_k", -1, "schedule.hysteresis_k"},
		{"negative preheat", "schedule.preheat_margin_minutes", -1, "schedule.preheat_margin_minutes"},
		{"zero horizon", "schedule.horizon_hours", 0, "schedule.horizon_hours"},
		{"empty vacation title", "calendar.vacation_title", "", "calendar.vacation_title"},
		{"empty training keyword", "calendar.training_keywords", []string{""}, "calendar.training_keywords[0]"},
		{"empty person", "calendar.people", []string{"Persona1", " "}, "calendar.people[1]"},
		{"zero tariff", "tariff_eur_per_kwh", 0, "tariff_eur_per_kwh"},
		// Review R10: the edges of each range.
		{"inlet equal to mix", "termometri.fallback_inlet_c", 38, "termometri.fallback_inlet_c"},
		{"cutoff equal to ambient", "tank.cutoff_c", 18, "tank.cutoff_c: got 18"}, // its own error, not min_useful_c's mention
		{"usable fraction just above one", "tank.usable_fraction", 1.005, "tank.usable_fraction"},
		{"min useful equal to cutoff", "shower.min_useful_c", 90, "shower.min_useful_c"},
		{"hour 24", "schedule.night.start", "24:00", "schedule.night.start"},
		{"minute 60", "schedule.night.start", "12:60", "schedule.night.start"},
		{"listen port 65536", "listen", "127.0.0.1:65536", "listen"},
		{"empty day window", "schedule.day.end", "08:00", "schedule.day"},
		{"zero thermostat band", "tank.thermostat_band_k", 0, "tank.thermostat_band_k"},
		{"thermostat band down to the mix", "tank.thermostat_band_k", 52, "tank.thermostat_band_k"},
		{"unknown field", "modes", "dry-run", "modes"},
		{"unknown nested field", "plug.port", 80, "port"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, err := parse(withField(t, c.path, c.value), testHome)
			if err == nil {
				t.Fatal("want error")
			}
			if !strings.Contains(err.Error(), c.field) {
				t.Errorf("error %q does not name field %q", err, c.field)
			}
		})
	}
}

// TestParseAcceptsTheEdges (review R10): the closed ends of each range are valid.
func TestParseAcceptsTheEdges(t *testing.T) {
	cases := []struct {
		name  string
		path  string
		value any
		check func(Config) bool
	}{
		{"inlet zero", "termometri.fallback_inlet_c", 0, func(c Config) bool { return c.Termometri.FallbackInletC == 0 }},
		{"usable fraction one", "tank.usable_fraction", 1, func(c Config) bool { return c.Tank.UsableFraction == 1 }},
		{"thermostat band just above the mix", "tank.thermostat_band_k", 51.9, func(c Config) bool { return c.Tank.ThermostatBandK == 51.9 }},
		{"small thermostat band", "tank.thermostat_band_k", 0.1, func(c Config) bool { return c.Tank.ThermostatBandK == 0.1 }},
		{"min useful equal to mix", "shower.min_useful_c", 38, func(c Config) bool { return c.Shower.MinUsefulC == 38 }},
		{"no hysteresis", "schedule.hysteresis_k", 0, func(c Config) bool { return c.Schedule.HysteresisK == 0 }},
		{"no failsafe tolerance", "schedule.failsafe_tolerance_minutes", 0, func(c Config) bool { return c.Schedule.FailsafeTolerance == 0 }},
		{"no preheat margin", "schedule.preheat_margin_minutes", 0, func(c Config) bool { return c.Schedule.PreheatMargin == 0 }},
		{"listen port 1", "listen", "127.0.0.1:1", func(c Config) bool { return c.Listen == "127.0.0.1:1" }},
		{"listen port 65535", "listen", "127.0.0.1:65535", func(c Config) bool { return c.Listen == "127.0.0.1:65535" }},
		{"last minute of the day", "schedule.night.start", "23:59", func(c Config) bool { return c.Schedule.Night.Start == Clock{Hour: 23, Minute: 59} }},
		{"midnight", "schedule.night.start", "00:00", func(c Config) bool { return c.Schedule.Night.Start == Clock{} }},
		{"bare tilde is the home directory", "database", "~", func(c Config) bool { return c.Database == testHome }},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			cfg, err := parse(withField(t, c.path, c.value), testHome)
			if err != nil {
				t.Fatalf("rejected: %v", err)
			}
			if !c.check(cfg) {
				t.Errorf("%s = %v not reflected in the config", c.path, c.value)
			}
		})
	}
}

func TestParseReportsEveryInvalidField(t *testing.T) {
	var root map[string]any
	if err := json.Unmarshal([]byte(validJSON), &root); err != nil {
		t.Fatal(err)
	}
	root["mode"] = "auto"
	root["listen"] = "0.0.0.0:8765"
	data, err := json.Marshal(root)
	if err != nil {
		t.Fatal(err)
	}
	_, err = parse(data, testHome)
	if err == nil {
		t.Fatal("want error")
	}
	for _, field := range []string{"mode", "listen"} {
		if !strings.Contains(err.Error(), field+":") {
			t.Errorf("error %q does not report %q", err, field)
		}
	}
}

func TestListenAcceptsLoopback(t *testing.T) {
	for _, addr := range []string{"127.0.0.1:8765", "[::1]:8765", "localhost:8765", "127.0.0.2:1"} {
		t.Run(addr, func(t *testing.T) {
			if _, err := parse(withField(t, "listen", addr), testHome); err != nil {
				t.Errorf("listen %q rejected: %v", addr, err)
			}
		})
	}
}

func TestLiveModeAccepted(t *testing.T) {
	cfg, err := parse(withField(t, "mode", "live"), testHome)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Mode != ModeLive {
		t.Errorf("mode = %q, want %q", cfg.Mode, ModeLive)
	}
}

func TestExpandHome(t *testing.T) {
	cases := []struct {
		in, want string
	}{
		{"~", testHome},
		{"~/a/b.sqlite", testHome + "/a/b.sqlite"},
		{"/abs/path.sqlite", "/abs/path.sqlite"},
		{"~other/x", "~other/x"},
	}
	for _, c := range cases {
		if got := expandHome(c.in, testHome); got != c.want {
			t.Errorf("expandHome(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestParseClock(t *testing.T) {
	valid := map[string]Clock{
		"00:00": {0, 0},
		"06:05": {6, 5},
		"23:59": {23, 59},
	}
	for in, want := range valid {
		got, err := parseClock(in)
		if err != nil || got != want {
			t.Errorf("parseClock(%q) = %v, %v; want %v", in, got, err, want)
		}
		if got.String() != in {
			t.Errorf("Clock(%q).String() = %q", in, got.String())
		}
	}
	for _, in := range []string{"", "24:00", "12:60", "1200", "7:05", "07:5", "ab:cd", "-1:00", "07:05:00", " 07:05", "+7:05"} {
		if _, err := parseClock(in); err == nil {
			t.Errorf("parseClock(%q) must fail", in)
		}
	}
}

func TestParseWeekday(t *testing.T) {
	valid := map[string]time.Weekday{
		"mon": time.Monday, "tue": time.Tuesday, "wed": time.Wednesday, "thu": time.Thursday,
		"fri": time.Friday, "sat": time.Saturday, "sun": time.Sunday, "Sun": time.Sunday,
	}
	for in, want := range valid {
		got, err := parseWeekday(in)
		if err != nil || got != want {
			t.Errorf("parseWeekday(%q) = %v, %v; want %v", in, got, err, want)
		}
	}
	for _, in := range []string{"", "monday", "lun", "x"} {
		if _, err := parseWeekday(in); err == nil {
			t.Errorf("parseWeekday(%q) must fail", in)
		}
	}
}
