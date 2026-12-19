// ABOUTME: Tests for the command line: dispatch, usage, the refusal of live mode, imports, date parsing and the replay report
// ABOUTME: Runs the commands in-process on temporary stores and config files, with UTC as the wall clock

package main

import (
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/maroffo/acquacalda/internal/config"
	"github.com/maroffo/acquacalda/internal/cycles"
	"github.com/maroffo/acquacalda/internal/engine"
	"github.com/maroffo/acquacalda/internal/schedule"
	"github.com/maroffo/acquacalda/internal/synth"
)

func TestUsage(t *testing.T) {
	code, _, stderr := runCLI(t)
	if code != 2 || !strings.Contains(stderr, "replay") || !strings.Contains(stderr, "import-calendar") {
		t.Errorf("no arguments: exit %d, stderr %q; want 2 and the usage", code, stderr)
	}
	if code, _, stderr := runCLI(t, "frobnicate"); code != 2 || !strings.Contains(stderr, "frobnicate") {
		t.Errorf("unknown command: exit %d, stderr %q", code, stderr)
	}
	if code, stdout, _ := runCLI(t, "help"); code != 0 || !strings.Contains(stdout, "run") {
		t.Errorf("help: exit %d, stdout %q", code, stdout)
	}
	if code, _, _ := runCLI(t, "replay", "-nope"); code != 2 {
		t.Errorf("bad flag: exit %d, want 2", code)
	}
	code, _, stderr = runCLI(t, "replay", "-h")
	if code != 0 {
		t.Errorf("-h: exit %d, want 0", code)
	}
	// Review m10: the help says what a date and an instant mean for -to.
	if want := "fine del periodo: AAAA-MM-GG include tutto quel giorno; un istante RFC 3339 è escluso"; !strings.Contains(stderr, want) {
		t.Errorf("replay -h lacks %q:\n%s", want, stderr)
	}
}

func TestRunRefusesLiveMode(t *testing.T) {
	dir := t.TempDir()
	cfgPath, dbPath := writeConfig(t, dir, config.ModeLive)
	code, _, stderr := runCLI(t, "run", "-config", cfgPath)
	if code != 1 || !strings.Contains(stderr, "live") || !strings.Contains(stderr, "dry-run") {
		t.Errorf("exit %d, stderr %q; want 1 and a clear refusal of live mode", code, stderr)
	}
	if _, err := os.Stat(dbPath); !os.IsNotExist(err) {
		t.Errorf("run in live mode touched the database (stat err %v)", err)
	}
}

func TestRunNeedsTheKey(t *testing.T) {
	cfgPath, _ := writeConfig(t, t.TempDir(), config.ModeDryRun)
	code, _, stderr := runCLI(t, "run", "-config", cfgPath)
	if code != 1 || !strings.Contains(stderr, "acquacalda-test-not-in-keychain") {
		t.Errorf("exit %d, stderr %q; want 1 naming the missing Keychain service", code, stderr)
	}
}

func TestConfigErrors(t *testing.T) {
	code, _, stderr := runCLI(t, "replay", "-config", filepath.Join(t.TempDir(), "none.json"))
	if code != 1 || !strings.Contains(stderr, "none.json") {
		t.Errorf("missing config: exit %d, stderr %q", code, stderr)
	}
}

func TestImportLogger(t *testing.T) {
	dir := t.TempDir()
	cfgPath, dbPath := writeConfig(t, dir, config.ModeDryRun)
	src := filepath.Join(dir, "logger.sqlite")
	db, err := sql.Open("sqlite", src)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(t.Context(), `CREATE TABLE samples (ts INTEGER PRIMARY KEY, onoff INTEGER, power_raw INTEGER, voltage_raw INTEGER, current_raw INTEGER);
		INSERT INTO samples VALUES (1893974400, 1, 1240000, 2300, 5390), (1893974430, 1, 0, 2301, 0), (1893974460, NULL, 0, 2301, 0);`); err != nil {
		t.Fatal(err)
	}
	_ = db.Close()

	code, stdout, stderr := runCLI(t, "import-logger", "-config", cfgPath, src)
	if code != 0 || !strings.Contains(stdout, "2 campioni nuovi") {
		t.Fatalf("exit %d, stdout %q, stderr %q; want 2 new samples", code, stdout, stderr)
	}
	if code, stdout, _ := runCLI(t, "import-logger", "-config", cfgPath, src); code != 0 || !strings.Contains(stdout, "0 campioni nuovi") {
		t.Errorf("second import: exit %d, stdout %q; want 0 new samples", code, stdout)
	}
	st := openStore(t, dbPath)
	if x, ok, err := st.LatestSample(t.Context()); err != nil || !ok || x.PowerW != 0 || x.At.Unix() != 1893974430 {
		t.Errorf("latest sample %+v %v %v", x, ok, err)
	}
	if code, _, stderr := runCLI(t, "import-logger", "-config", cfgPath); code != 2 || !strings.Contains(stderr, "import-logger") {
		t.Errorf("missing path: exit %d, stderr %q", code, stderr)
	}
}

func TestImportCalendar(t *testing.T) {
	dir := t.TempDir()
	cfgPath, dbPath := writeConfig(t, dir, config.ModeDryRun)
	file := filepath.Join(dir, "calendar.json")
	write := func(body string) {
		if err := os.WriteFile(file, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(`{"events":[
		{"title":"Allenamento","start":"2030-01-08T18:10:00Z","end":"2030-01-08T19:20:00Z"},
		{"title":"Persona1 a Roma","start":"2030-01-09T00:00:00Z","end":"2030-01-11T00:00:00Z"}]}`)
	code, stdout, stderr := runCLI(t, "import-calendar", "-config", cfgPath, file)
	if code != 0 || !strings.Contains(stdout, "2 eventi") {
		t.Fatalf("exit %d, stdout %q, stderr %q", code, stdout, stderr)
	}

	// A second file replaces the events in its own period only.
	write(`{"events":[{"title":"Vacanza","start":"2030-01-10T00:00:00Z","end":"2030-01-12T00:00:00Z"}]}`)
	if code, _, stderr := runCLI(t, "import-calendar", "-config", cfgPath, file); code != 0 {
		t.Fatalf("second import: exit %d, stderr %q", code, stderr)
	}
	st := openStore(t, dbPath)
	events, err := st.Events(t.Context(), monday, monday.AddDate(0, 0, 14))
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 2 || events[0].Title != "Allenamento" || events[1].Title != "Vacanza" {
		t.Errorf("events %+v, want the training kept and the trip replaced by the vacation", events)
	}

	for name, body := range map[string]string{
		"no events":      `{"events":[]}`,
		"unknown field":  `{"events":[],"x":1}`,
		"reversed event": `{"events":[{"title":"x","start":"2030-01-08T19:20:00Z","end":"2030-01-08T18:10:00Z"}]}`,
		"not JSON":       `[`,
	} {
		write(body)
		if code, _, stderr := runCLI(t, "import-calendar", "-config", cfgPath, file); code != 1 || stderr == "" {
			t.Errorf("%s: exit %d, stderr %q; want an error", name, code, stderr)
		}
	}
}

func TestParseWhen(t *testing.T) {
	rome := time.FixedZone("CET", 3600)
	tests := []struct {
		in       string
		endOfDay bool
		want     time.Time
		wantErr  bool
	}{
		{"2026-12-17", false, time.Date(2026, 12, 17, 0, 0, 0, 0, rome), false},
		{"2026-12-17", true, time.Date(2026, 12, 18, 0, 0, 0, 0, rome), false},
		{"2026-12-17T08:30:00+01:00", false, time.Date(2026, 12, 17, 8, 30, 0, 0, rome), false},
		{"2026-12-17T08:30:00Z", true, time.Date(2026, 12, 17, 8, 30, 0, 0, time.UTC), false},
		{"17/12/2026", false, time.Time{}, true},
		{"", false, time.Time{}, true},
	}
	for _, tc := range tests {
		got, err := parseWhen(tc.in, rome, tc.endOfDay)
		if (err != nil) != tc.wantErr || (err == nil && !got.Equal(tc.want)) {
			t.Errorf("parseWhen(%q, %v) = %v, %v; want %v, error %v", tc.in, tc.endOfDay, got, err, tc.want, tc.wantErr)
		}
	}
}

// replayFixture stores two days with a cold shower right after the Monday day window.
func replayFixture(t *testing.T) (cfgPath string) {
	t.Helper()
	cfgPath, dbPath := writeConfig(t, t.TempDir(), config.ModeDryRun)
	sc := synth.Default(monday, monday.AddDate(0, 0, 2))
	sc.Draws = []cycles.Draw{{At: hm(0, 7, 0), EnergyWh: 3000}, {At: hm(0, 16, 23), EnergyWh: 5500}, {At: hm(1, 7, 30), EnergyWh: 2400}}
	sc.Holes = []schedule.Interval{{Start: hm(1, 12, 0), End: hm(1, 12, 10)}}
	insertSamples(t, dbPath, sc.Samples())
	return cfgPath
}

func TestReplayText(t *testing.T) {
	t.Parallel()
	cfgPath := replayFixture(t)
	code, stdout, stderr := runCLI(t, "replay", "-config", cfgPath)
	if code != 0 {
		t.Fatalf("exit %d, stderr %q", code, stderr)
	}
	for _, want := range []string{
		"Periodo simulato: dal lun 07/01/2030",
		"Non simulato (prima del primo stacco del termostato): dal lun 07/01/2030 00:00 al lun 07/01/2030 0",
		"Cicli:",
		"Prelievi stimati: 3",
		"Energia vera (misurata dalla presa, per verificare il modello): ",
		"Sempre acceso simulato (stesso modello, stessi prelievi): ",
		"Frazione utile 0,70",
		"Frazione utile 0,85 (configurata)",
		"Frazione utile 1,00",
		"Serbatoio vero alla fine: 8",
		"energia ombra a parità di serbatoio finale",
		"Legenda: frazione utile = ",
		"; sempre acceso = ",
		"lun 07/01 16:2",
		"minuti con meno docce del richiesto",
		"Lacune nei dati",
		"mar 08/01/2030",
	} {
		if !strings.Contains(stdout, want) {
			t.Errorf("output lacks %q:\n%s", want, stdout)
		}
	}
	// Review M4: the fixture has a data hole, so every saving is marked approximate.
	if n := len(regexp.MustCompile(`risparmio rispetto allo scaldabagno sempre acceso, simulato con lo stesso modello: -?\d+,\d\d kWh, -?\d+,\d\d € \(-?\d+,\d%\) \(approssimato\)`).FindAllString(stdout, -1)); n != 3 {
		t.Errorf("%d savings against the always-on baseline marked approximate, want all 3:\n%s", n, stdout)
	}
	// Review R4: the shadows end against the baseline's tank, and the model error is visible.
	if n := len(regexp.MustCompile(`serbatoio alla fine: ombra \d+,\d °C, sempre acceso \d+,\d °C`).FindAllString(stdout, -1)); n != 3 {
		t.Errorf("%d shadows compare their end with the always-on one, want 3:\n%s", n, stdout)
	}
	// Review T1: the band the baseline uses, next to the one measured on the standby cycles.
	if !regexp.MustCompile(`Banda del termostato: configurata 3,0 K, stimata dai cicli di sole dispersioni \d+,\d K \(\d+ cicli\)`).MatchString(stdout) {
		t.Errorf("output lacks the configured and estimated thermostat band:\n%s", stdout)
	}
	if !regexp.MustCompile(`Errore del modello \(energia vera meno sempre acceso simulato, a parità di serbatoio finale\): [+-]?\d+,\d\d kWh \([+-]?\d+,\d%\) \(approssimato\)`).MatchString(stdout) {
		t.Errorf("output lacks the model error with its sign and percentage:\n%s", stdout)
	}
	if regexp.MustCompile(`\d\.\d`).MatchString(stdout) {
		t.Errorf("numbers should use the decimal comma:\n%s", stdout)
	}
	if strings.ContainsRune(stdout, '\u2014') {
		t.Errorf("output contains an em dash")
	}
}

func TestBandLine(t *testing.T) {
	t.Parallel()
	k := 2.26
	for _, c := range []struct {
		band engine.ThermostatBand
		want string
	}{
		{engine.ThermostatBand{ConfiguredK: 2.5, EstimatedK: &k, Cycles: 7}, "Banda del termostato: configurata 2,5 K, stimata dai cicli di sole dispersioni 2,3 K (7 cicli)"},
		{engine.ThermostatBand{ConfiguredK: 2.5, EstimatedK: &k, Cycles: 1}, "Banda del termostato: configurata 2,5 K, stimata dai cicli di sole dispersioni 2,3 K (1 ciclo)"},
		{engine.ThermostatBand{ConfiguredK: 2.5}, "Banda del termostato: configurata 2,5 K, nessun ciclo di sole dispersioni per stimarla"},
	} {
		if got := bandLine(c.band); got != c.want {
			t.Errorf("bandLine(%+v) = %q, want %q", c.band, got, c.want)
		}
	}
}

func TestSigned(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		x    float64
		want string
	}{{0.158, "+0,16"}, {-0.158, "-0,16"}, {0, "0,00"}, {0.001, "0,00"}, {-0.001, "0,00"}, {12, "+12,00"}} {
		if got := signed(c.x, 2); got != c.want {
			t.Errorf("signed(%v, 2) = %q, want %q", c.x, got, c.want)
		}
	}
}

func TestReplayJSONAndPeriod(t *testing.T) {
	t.Parallel()
	cfgPath := replayFixture(t)
	code, stdout, stderr := runCLI(t, "replay", "-config", cfgPath, "-json", "-from", "2030-01-07", "-to", "2030-01-07")
	if code != 0 {
		t.Fatalf("exit %d, stderr %q", code, stderr)
	}
	var res engine.Result
	if err := json.Unmarshal([]byte(stdout), &res); err != nil {
		t.Fatalf("output is not a Result: %v\n%s", err, stdout)
	}
	if !res.From.Equal(monday) || !res.To.Equal(monday.AddDate(0, 0, 1)) || !res.EnoughData {
		t.Errorf("period %v to %v enough %v, want Monday only", res.From, res.To, res.EnoughData)
	}
	if res.Decision == nil || !res.Decision.At.Equal(res.End) || !res.End.Before(res.To) {
		t.Errorf("decision %+v, want it at the end of the simulated period %v", res.Decision, res.End)
	}

	// Defaults: from the first to the last sample.
	code, stdout, _ = runCLI(t, "replay", "-config", cfgPath, "-json")
	if code != 0 {
		t.Fatal(code)
	}
	if err := json.Unmarshal([]byte(stdout), &res); err != nil {
		t.Fatal(err)
	}
	if !res.From.Equal(monday) || !res.DataEnd.Equal(hm(1, 23, 59).Add(30*time.Second)) || !res.To.After(res.DataEnd) {
		t.Errorf("default period %v to %v (data end %v), want the whole data", res.From, res.To, res.DataEnd)
	}
}

func TestReplayErrors(t *testing.T) {
	t.Parallel()
	cfgPath, _ := writeConfig(t, t.TempDir(), config.ModeDryRun)
	if code, _, stderr := runCLI(t, "replay", "-config", cfgPath); code != 1 || !strings.Contains(stderr, "import-logger") {
		t.Errorf("empty store: exit %d, stderr %q; want a hint to import", code, stderr)
	}
	cfgPath = replayFixture(t)
	if code, _, stderr := runCLI(t, "replay", "-config", cfgPath, "-from", "ieri"); code != 2 || !strings.Contains(stderr, "-from") {
		t.Errorf("bad -from: exit %d, stderr %q", code, stderr)
	}
	if code, _, stderr := runCLI(t, "replay", "-config", cfgPath, "-from", "2030-01-08", "-to", "2030-01-07"); code != 1 || !strings.Contains(stderr, "prima") {
		t.Errorf("reversed period: exit %d, stderr %q", code, stderr)
	}
	if code, stdout, _ := runCLI(t, "replay", "-config", cfgPath, "-from", "2030-01-07T00:00:00Z", "-to", "2030-01-07T03:00:00Z"); code != 0 || !strings.Contains(stdout, "dati insufficienti") || !strings.Contains(stdout, "Non simulato: dal lun 07/01/2030 00:00") {
		t.Errorf("period without a cutoff: exit %d, stdout %q; want the not-enough-data message", code, stdout)
	}
}
