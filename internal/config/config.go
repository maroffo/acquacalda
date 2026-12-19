// ABOUTME: Loads and validates the acquacalda JSON configuration file
// ABOUTME: Expands ~ in paths, parses clock times and weekdays, and reports every invalid field by name

package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// Mode says whether the service may switch the plug.
type Mode string

const (
	// ModeDryRun computes and stores decisions without switching the plug.
	ModeDryRun Mode = "dry-run"
	// ModeLive switches the plug according to the decisions.
	ModeLive Mode = "live"
)

// Clock is a time of day with minute resolution, written "HH:MM" in the file.
type Clock struct {
	Hour, Minute int
}

// String formats the clock as "HH:MM".
func (c Clock) String() string {
	return fmt.Sprintf("%02d:%02d", c.Hour, c.Minute)
}

// Config is the validated service configuration.
type Config struct {
	Mode            Mode
	Listen          string
	Database        string
	Plug            Plug
	Termometri      Termometri
	Tank            Tank
	Shower          Shower
	Schedule        Schedule
	Calendar        Calendar
	TariffEURPerKWh float64
}

// Plug locates the Meross plug and its key in the Keychain.
type Plug struct {
	Host            string
	KeychainService string
	PollInterval    time.Duration
	Timeout         time.Duration
}

// Termometri locates the termometri database and the outdoor sensor used as inlet temperature.
type Termometri struct {
	Database        string  `json:"database"`
	OutdoorSensorID string  `json:"outdoor_sensor_id"`
	FallbackInletC  float64 `json:"fallback_inlet_c"`
}

// Tank holds the physical parameters of the water heater.
type Tank struct {
	Liters         float64 `json:"liters"`
	HeaterW        float64 `json:"heater_w"`
	CutoffC        float64 `json:"cutoff_c"`
	AmbientC       float64 `json:"ambient_c"`
	LossWAtCutoff  float64 `json:"loss_w_at_cutoff"`
	UsableFraction float64 `json:"usable_fraction"`
	// ThermostatBandK is how far below the cutoff the heater's own thermostat lets the tank
	// cool before heating again, when the plug is left on.
	ThermostatBandK float64 `json:"thermostat_band_k"`
}

// Shower describes one shower and how many must be ready by default.
type Shower struct {
	Liters     float64 `json:"liters"`
	MixC       float64 `json:"mix_c"`
	MinUsefulC float64 `json:"min_useful_c"`
	BaseCount  int     `json:"base_count"`
}

// Window is a daily time window; End before Start means it crosses midnight.
type Window struct {
	Start, End Clock
}

// DayWindow is a daily time window that applies only on some weekdays.
type DayWindow struct {
	Start, End Clock
	Weekdays   []time.Weekday
}

// WeeklyCharge is the weekly heating up to the thermostat cutoff.
type WeeklyCharge struct {
	Weekday     time.Weekday
	Start       Clock
	MaxDuration time.Duration
}

// Schedule holds the saving windows, the plug failsafe timers and the policy tuning.
type Schedule struct {
	Night             Window
	Day               DayWindow
	WeeklyFullCharge  WeeklyCharge
	FailsafeTimers    []Clock
	FailsafeTolerance time.Duration
	ManualOverride    time.Duration
	HysteresisK       float64
	PreheatMargin     time.Duration
	Horizon           time.Duration
}

// Calendar holds the words that classify calendar events.
type Calendar struct {
	VacationTitle    string   `json:"vacation_title"`
	TrainingKeywords []string `json:"training_keywords"`
	People           []string `json:"people"`
}

// file mirrors the JSON layout; fields that need parsing are kept as written.
type file struct {
	Mode     Mode   `json:"mode"`
	Listen   string `json:"listen"`
	Database string `json:"database"`
	Plug     struct {
		Host            string `json:"host"`
		KeychainService string `json:"keychain_service"`
		PollSeconds     int    `json:"poll_seconds"`
		TimeoutSeconds  int    `json:"timeout_seconds"`
	} `json:"plug"`
	Termometri Termometri `json:"termometri"`
	Tank       Tank       `json:"tank"`
	Shower     Shower     `json:"shower"`
	Schedule   struct {
		Night struct {
			Start string `json:"start"`
			End   string `json:"end"`
		} `json:"night"`
		Day struct {
			Start    string   `json:"start"`
			End      string   `json:"end"`
			Weekdays []string `json:"weekdays"`
		} `json:"day"`
		WeeklyFullCharge struct {
			Weekday  string `json:"weekday"`
			Start    string `json:"start"`
			MaxHours int    `json:"max_hours"`
		} `json:"weekly_full_charge"`
		FailsafeTimers           []string `json:"failsafe_timers"`
		FailsafeToleranceMinutes int      `json:"failsafe_tolerance_minutes"`
		ManualOverrideMinutes    int      `json:"manual_override_minutes"`
		HysteresisK              float64  `json:"hysteresis_k"`
		PreheatMarginMinutes     int      `json:"preheat_margin_minutes"`
		HorizonHours             int      `json:"horizon_hours"`
	} `json:"schedule"`
	Calendar        Calendar `json:"calendar"`
	TariffEURPerKWh float64  `json:"tariff_eur_per_kwh"`
}

// DefaultPath returns ~/Library/Application Support/acquacalda/config.json.
func DefaultPath() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("config: home directory: %w", err)
	}
	return filepath.Join(home, "Library", "Application Support", "acquacalda", "config.json"), nil
}

// Load reads, parses and validates the configuration file at path.
func Load(path string) (Config, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return Config{}, fmt.Errorf("config: %w; copia config.example.json in quel percorso e adattalo (vedi il README, sezione Configurazione)", err)
	}
	if err != nil {
		return Config{}, fmt.Errorf("config: %w", err)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return Config{}, fmt.Errorf("config: home directory: %w", err)
	}
	cfg, err := parse(data, home)
	if err != nil {
		return Config{}, fmt.Errorf("config %s: %w", path, err)
	}
	return cfg, nil
}

func parse(data []byte, home string) (Config, error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	var f file
	if err := dec.Decode(&f); err != nil {
		return Config{}, err
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return Config{}, errors.New("unexpected data after the JSON object")
	}

	v := &validator{home: home}
	cfg := Config{
		Mode:            f.Mode,
		Listen:          f.Listen,
		Database:        v.path("database", f.Database),
		Termometri:      f.Termometri,
		Tank:            f.Tank,
		Shower:          f.Shower,
		Calendar:        f.Calendar,
		TariffEURPerKWh: f.TariffEURPerKWh,
	}

	if f.Mode != ModeDryRun && f.Mode != ModeLive {
		v.failf("mode", "got %q, want %q or %q", f.Mode, ModeDryRun, ModeLive)
	}
	if err := checkListen(f.Listen); err != nil {
		v.failf("listen", "%v", err)
	}

	cfg.Plug = Plug{
		Host:            f.Plug.Host,
		KeychainService: f.Plug.KeychainService,
		PollInterval:    time.Duration(f.Plug.PollSeconds) * time.Second,
		Timeout:         time.Duration(f.Plug.TimeoutSeconds) * time.Second,
	}
	v.nonEmpty("plug.host", f.Plug.Host)
	v.nonEmpty("plug.keychain_service", f.Plug.KeychainService)
	v.positive("plug.poll_seconds", float64(f.Plug.PollSeconds))
	v.positive("plug.timeout_seconds", float64(f.Plug.TimeoutSeconds))

	cfg.Termometri.Database = v.path("termometri.database", f.Termometri.Database)
	v.nonEmpty("termometri.outdoor_sensor_id", f.Termometri.OutdoorSensorID)
	if f.Termometri.FallbackInletC < 0 || f.Termometri.FallbackInletC >= f.Shower.MixC {
		v.failf("termometri.fallback_inlet_c", "got %g, want at least 0 and below shower.mix_c", f.Termometri.FallbackInletC)
	}

	v.positive("tank.liters", f.Tank.Liters)
	v.positive("tank.heater_w", f.Tank.HeaterW)
	if f.Tank.CutoffC <= f.Tank.AmbientC {
		v.failf("tank.cutoff_c", "got %g, want above tank.ambient_c (%g)", f.Tank.CutoffC, f.Tank.AmbientC)
	}
	v.positive("tank.loss_w_at_cutoff", f.Tank.LossWAtCutoff)
	if f.Tank.UsableFraction <= 0 || f.Tank.UsableFraction > 1 {
		v.failf("tank.usable_fraction", "got %g, want above 0 and at most 1", f.Tank.UsableFraction)
	}
	if band := f.Tank.ThermostatBandK; band <= 0 || band >= f.Tank.CutoffC-f.Shower.MixC {
		v.failf("tank.thermostat_band_k", "got %g, want above 0 and below tank.cutoff_c - shower.mix_c (%g)", band, f.Tank.CutoffC-f.Shower.MixC)
	}

	v.positive("shower.liters", f.Shower.Liters)
	v.positive("shower.mix_c", f.Shower.MixC)
	if f.Shower.MinUsefulC < f.Shower.MixC || f.Shower.MinUsefulC >= f.Tank.CutoffC {
		v.failf("shower.min_useful_c", "got %g, want at least shower.mix_c and below tank.cutoff_c", f.Shower.MinUsefulC)
	}
	v.positive("shower.base_count", float64(f.Shower.BaseCount))

	s := f.Schedule
	cfg.Schedule = Schedule{
		Night: Window{
			Start: v.clock("schedule.night.start", s.Night.Start),
			End:   v.clock("schedule.night.end", s.Night.End),
		},
		Day: DayWindow{
			Start: v.clock("schedule.day.start", s.Day.Start),
			End:   v.clock("schedule.day.end", s.Day.End),
		},
		WeeklyFullCharge: WeeklyCharge{
			Weekday:     v.weekday("schedule.weekly_full_charge.weekday", s.WeeklyFullCharge.Weekday),
			Start:       v.clock("schedule.weekly_full_charge.start", s.WeeklyFullCharge.Start),
			MaxDuration: time.Duration(s.WeeklyFullCharge.MaxHours) * time.Hour,
		},
		FailsafeTolerance: time.Duration(s.FailsafeToleranceMinutes) * time.Minute,
		ManualOverride:    time.Duration(s.ManualOverrideMinutes) * time.Minute,
		HysteresisK:       s.HysteresisK,
		PreheatMargin:     time.Duration(s.PreheatMarginMinutes) * time.Minute,
		Horizon:           time.Duration(s.HorizonHours) * time.Hour,
	}
	if s.Night.Start != "" && s.Night.Start == s.Night.End {
		v.failf("schedule.night", "start and end are both %s", s.Night.Start)
	}
	if s.Day.Start != "" && s.Day.Start == s.Day.End {
		v.failf("schedule.day", "start and end are both %s", s.Day.Start)
	}
	if len(s.Day.Weekdays) == 0 {
		v.failf("schedule.day.weekdays", "must list at least one weekday")
	}
	for i, d := range s.Day.Weekdays {
		cfg.Schedule.Day.Weekdays = append(cfg.Schedule.Day.Weekdays, v.weekday(fmt.Sprintf("schedule.day.weekdays[%d]", i), d))
	}
	v.positive("schedule.weekly_full_charge.max_hours", float64(s.WeeklyFullCharge.MaxHours))
	for i, c := range s.FailsafeTimers {
		cfg.Schedule.FailsafeTimers = append(cfg.Schedule.FailsafeTimers, v.clock(fmt.Sprintf("schedule.failsafe_timers[%d]", i), c))
	}
	v.notNegative("schedule.failsafe_tolerance_minutes", float64(s.FailsafeToleranceMinutes))
	v.positive("schedule.manual_override_minutes", float64(s.ManualOverrideMinutes))
	v.notNegative("schedule.hysteresis_k", s.HysteresisK)
	v.notNegative("schedule.preheat_margin_minutes", float64(s.PreheatMarginMinutes))
	v.positive("schedule.horizon_hours", float64(s.HorizonHours))

	v.nonEmpty("calendar.vacation_title", f.Calendar.VacationTitle)
	for i, k := range f.Calendar.TrainingKeywords {
		v.nonEmpty(fmt.Sprintf("calendar.training_keywords[%d]", i), k)
	}
	for i, p := range f.Calendar.People {
		v.nonEmpty(fmt.Sprintf("calendar.people[%d]", i), p)
	}

	v.positive("tariff_eur_per_kwh", f.TariffEURPerKWh)

	if err := errors.Join(v.errs...); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

// validator collects one error per invalid field, each prefixed with the field's JSON path.
type validator struct {
	home string
	errs []error
}

func (v *validator) failf(field, format string, args ...any) {
	v.errs = append(v.errs, fmt.Errorf("%s: %s", field, fmt.Sprintf(format, args...)))
}

func (v *validator) nonEmpty(field, s string) {
	if strings.TrimSpace(s) == "" {
		v.failf(field, "must not be empty")
	}
}

func (v *validator) positive(field string, x float64) {
	if x <= 0 {
		v.failf(field, "got %g, want a positive value", x)
	}
}

func (v *validator) notNegative(field string, x float64) {
	if x < 0 {
		v.failf(field, "got %g, want zero or more", x)
	}
}

func (v *validator) clock(field, s string) Clock {
	c, err := parseClock(s)
	if err != nil {
		v.failf(field, "%v", err)
	}
	return c
}

func (v *validator) weekday(field, s string) time.Weekday {
	d, err := parseWeekday(s)
	if err != nil {
		v.failf(field, "%v", err)
	}
	return d
}

// path expands a leading ~ and requires an absolute result.
func (v *validator) path(field, p string) string {
	if p == "" {
		v.failf(field, "must not be empty")
		return ""
	}
	expanded := expandHome(p, v.home)
	if !filepath.IsAbs(expanded) {
		v.failf(field, "%q must be an absolute path or start with ~/", p)
	}
	return expanded
}

// expandHome replaces a leading "~" or "~/" with home; "~user" forms are left unchanged.
func expandHome(p, home string) string {
	if p == "~" {
		return home
	}
	if rest, ok := strings.CutPrefix(p, "~/"); ok {
		return filepath.Join(home, rest)
	}
	return p
}

// parseClock parses exactly "HH:MM" with a 24-hour clock.
func parseClock(s string) (Clock, error) {
	bad := fmt.Errorf("invalid time %q, want HH:MM", s)
	if len(s) != 5 || s[2] != ':' {
		return Clock{}, bad
	}
	h, errH := twoDigits(s[:2])
	m, errM := twoDigits(s[3:])
	if errH != nil || errM != nil || h > 23 || m > 59 {
		return Clock{}, bad
	}
	return Clock{Hour: h, Minute: m}, nil
}

func twoDigits(s string) (int, error) {
	if s[0] < '0' || s[0] > '9' || s[1] < '0' || s[1] > '9' {
		return 0, errors.New("not two digits")
	}
	return int(s[0]-'0')*10 + int(s[1]-'0'), nil
}

var weekdays = map[string]time.Weekday{
	"sun": time.Sunday, "mon": time.Monday, "tue": time.Tuesday, "wed": time.Wednesday,
	"thu": time.Thursday, "fri": time.Friday, "sat": time.Saturday,
}

// parseWeekday parses a three-letter English weekday ("mon".."sun"), ignoring case.
func parseWeekday(s string) (time.Weekday, error) {
	d, ok := weekdays[strings.ToLower(s)]
	if !ok {
		return 0, fmt.Errorf("invalid weekday %q, want one of mon tue wed thu fri sat sun", s)
	}
	return d, nil
}

// checkListen accepts host:port where host is a loopback address or "localhost".
func checkListen(addr string) error {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return fmt.Errorf("got %q, want host:port", addr)
	}
	n, err := strconv.Atoi(port)
	if err != nil || n < 1 || n > 65535 {
		return fmt.Errorf("invalid port %q", port)
	}
	if host == "localhost" {
		return nil
	}
	ip, err := netip.ParseAddr(host)
	if err != nil || !ip.IsLoopback() {
		return fmt.Errorf("host %q is not a loopback address (use 127.0.0.1, ::1 or localhost)", host)
	}
	return nil
}
