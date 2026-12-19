// ABOUTME: Tests for the shower floor: vacation, night and day windows, training extension, trips, base need
// ABOUTME: Covers midnight wrap, half-open intervals, rule priority and both daylight saving transitions

package schedule

import (
	"testing"
	"time"
	_ "time/tzdata" // the tests need Europe/Rome on any machine
)

func rome(t *testing.T) *time.Location {
	t.Helper()
	loc, err := time.LoadLocation("Europe/Rome")
	if err != nil {
		t.Fatalf("load location: %v", err)
	}
	return loc
}

// testRules is a synthetic household: night 23:00-06:00 every day, day 09:00-16:00 on weekdays.
func testRules(loc *time.Location) Rules {
	return Rules{
		Location:         loc,
		Night:            Window{Start: Clock{23, 0}, End: Clock{6, 0}},
		Day:              Window{Start: Clock{9, 0}, End: Clock{16, 0}},
		DayWeekdays:      []time.Weekday{time.Monday, time.Tuesday, time.Wednesday, time.Thursday, time.Friday},
		BaseShowers:      2,
		VacationTitle:    "Vacanza",
		TrainingKeywords: []string{"Allenamento", "Palestra"},
		People:           []string{"Persona1", "Persona2"},
	}
}

func TestWindowContains(t *testing.T) {
	tests := []struct {
		name string
		w    Window
		c    Clock
		want bool
	}{
		{"inside a plain window", Window{Clock{9, 0}, Clock{16, 0}}, Clock{12, 0}, true},
		{"start is included", Window{Clock{9, 0}, Clock{16, 0}}, Clock{9, 0}, true},
		{"end is excluded", Window{Clock{9, 0}, Clock{16, 0}}, Clock{16, 0}, false},
		{"before a plain window", Window{Clock{9, 0}, Clock{16, 0}}, Clock{8, 59}, false},
		{"wrapping window, evening side", Window{Clock{23, 0}, Clock{6, 0}}, Clock{23, 30}, true},
		{"wrapping window, morning side", Window{Clock{23, 0}, Clock{6, 0}}, Clock{0, 30}, true},
		{"wrapping window, outside", Window{Clock{23, 0}, Clock{6, 0}}, Clock{12, 0}, false},
		{"wrapping window, end excluded", Window{Clock{23, 0}, Clock{6, 0}}, Clock{6, 0}, false},
		{"empty window contains nothing", Window{Clock{7, 0}, Clock{7, 0}}, Clock{7, 0}, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.w.contains(tc.c); got != tc.want {
				t.Errorf("contains(%v) = %v, want %v", tc.c, got, tc.want)
			}
		})
	}
}

func TestFloor(t *testing.T) {
	loc := rome(t)
	at := func(y int, m time.Month, d, h, min int) time.Time { return time.Date(y, m, d, h, min, 0, 0, loc) }
	ev := func(title string, start, end time.Time) Event { return Event{Title: title, Start: start, End: end} }

	// 2026-12-21 is a Monday, 2026-12-26 a Saturday.
	if wd := at(2026, 12, 21, 12, 0).Weekday(); wd != time.Monday {
		t.Fatalf("2026-12-21 is %v, the cases below assume Monday", wd)
	}
	mon := func(h, min int) time.Time { return at(2026, 12, 21, h, min) }
	tue := func(h, min int) time.Time { return at(2026, 12, 22, h, min) }
	sat := func(h, min int) time.Time { return at(2026, 12, 26, h, min) }

	training := ev("Allenamento squadra", mon(17, 0), mon(18, 30))

	tests := []struct {
		name   string
		mutate func(*Rules)
		in     Inputs
		t      time.Time
		want   Need
	}{
		// Rule 1: vacation.
		{"vacation covers t", nil, Inputs{Events: []Event{ev("  vacanza in montagna ", mon(0, 0), tue(0, 0))}}, mon(19, 0), Need{0, "vacanza"}},
		{"vacation end is excluded", nil, Inputs{Events: []Event{ev("Vacanza", sat(0, 0), mon(19, 0))}}, mon(19, 0), Need{2, "base"}},
		{"vacation beats the night", nil, Inputs{Events: []Event{ev("Vacanza", mon(0, 0), tue(0, 0))}}, mon(23, 30), Need{0, "vacanza"}},
		{"title must start with the vacation title", nil, Inputs{Events: []Event{ev("Niente vacanza", mon(0, 0), tue(0, 0))}}, mon(19, 0), Need{2, "base"}},
		{"empty vacation title matches nothing", func(r *Rules) { r.VacationTitle = "" }, Inputs{Events: []Event{ev("Riunione", mon(0, 0), tue(0, 0))}}, mon(19, 0), Need{2, "base"}},

		// Rule 2: night, wrapping midnight.
		{"night, evening side", nil, Inputs{}, mon(23, 30), Need{0, "notte"}},
		{"night, after midnight", nil, Inputs{}, tue(0, 30), Need{0, "notte"}},
		{"night, last minute", nil, Inputs{}, tue(5, 59), Need{0, "notte"}},
		{"night end is excluded", nil, Inputs{}, tue(6, 0), Need{2, "base"}},
		{"just before the night", nil, Inputs{}, mon(22, 59), Need{2, "base"}},
		{"night beats a trip", nil, Inputs{Events: []Event{ev("Persona1 a Roma", mon(0, 0), tue(12, 0))}}, mon(23, 30), Need{0, "notte"}},

		// Rule 3: day window on weekdays.
		{"day window start", nil, Inputs{}, mon(9, 0), Need{0, "giorno"}},
		{"day window last minute", nil, Inputs{}, mon(15, 59), Need{0, "giorno"}},
		{"day window end is excluded", nil, Inputs{}, mon(16, 0), Need{2, "base"}},
		{"before the day window", nil, Inputs{}, mon(8, 59), Need{2, "base"}},
		{"no day window on Saturday", nil, Inputs{}, sat(12, 0), Need{2, "base"}},
		{"at home disables the day window", nil, Inputs{AtHome: []Interval{{mon(0, 0), tue(0, 0)}}}, mon(12, 0), Need{2, "base"}},
		{"at home elsewhere does not", nil, Inputs{AtHome: []Interval{{tue(0, 0), at(2026, 12, 23, 0, 0)}}}, mon(12, 0), Need{0, "giorno"}},
		{"at home end is excluded", nil, Inputs{AtHome: []Interval{{mon(8, 0), mon(12, 0)}}}, mon(12, 0), Need{0, "giorno"}},

		// Rule 3: training extension.
		{"training extends the day window", nil, Inputs{Events: []Event{training}}, mon(16, 30), Need{0, "allenamento"}},
		{"training extension last minute", nil, Inputs{Events: []Event{training}}, mon(18, 29), Need{0, "allenamento"}},
		{"training extension ends with the training", nil, Inputs{Events: []Event{training}}, mon(18, 30), Need{2, "base"}},
		{"keyword match is case-insensitive and inside the title", nil, Inputs{Events: []Event{ev("Corsa e PALESTRA", mon(17, 0), mon(18, 0))}}, mon(17, 30), Need{0, "allenamento"}},
		{"earliest training end wins", nil, Inputs{Events: []Event{
			ev("Palestra", mon(19, 0), mon(20, 0)), training,
		}}, mon(19, 30), Need{2, "base"}},
		// Review M16: the result must not depend on the order of the events.
		{"earliest training end wins in time order too", nil, Inputs{Events: []Event{
			training, ev("Palestra", mon(19, 0), mon(20, 0)),
		}}, mon(19, 30), Need{2, "base"}},
		{"earliest training end wins among three", nil, Inputs{Events: []Event{
			ev("Palestra", mon(19, 0), mon(20, 0)), training, ev("Allenamento", mon(19, 30), mon(21, 0)),
		}}, mon(18, 29), Need{0, "allenamento"}},
		{"training ending inside the day window is ignored", nil, Inputs{Events: []Event{ev("Allenamento", mon(12, 0), mon(13, 0))}}, mon(16, 30), Need{2, "base"}},
		{"training ending after the night start is ignored", nil, Inputs{Events: []Event{ev("Allenamento", mon(22, 0), mon(23, 30))}}, mon(16, 30), Need{2, "base"}},
		{"training ending exactly at the night start counts", nil, Inputs{Events: []Event{ev("Allenamento", mon(22, 0), mon(23, 0))}}, mon(22, 30), Need{0, "allenamento"}},
		{"training on another day does not extend", nil, Inputs{Events: []Event{ev("Allenamento", tue(17, 0), tue(18, 30))}}, mon(16, 30), Need{2, "base"}},
		{"training that started the day before does not extend", nil, Inputs{Events: []Event{ev("Ritiro di allenamento", at(2026, 12, 20, 10, 0), mon(18, 0))}}, mon(16, 30), Need{2, "base"}},
		{"training on Saturday does not create a window", nil, Inputs{Events: []Event{ev("Allenamento", sat(17, 0), sat(18, 30))}}, sat(16, 30), Need{2, "base"}},
		{"training while at home does not extend", nil, Inputs{Events: []Event{training}, AtHome: []Interval{{mon(0, 0), tue(0, 0)}}}, mon(16, 30), Need{2, "base"}},
		{"non-training event does not extend", nil, Inputs{Events: []Event{ev("Dentista", mon(17, 0), mon(18, 30))}}, mon(16, 30), Need{2, "base"}},
		{"empty keyword matches nothing", func(r *Rules) { r.TrainingKeywords = []string{""} }, Inputs{Events: []Event{ev("Dentista", mon(17, 0), mon(18, 30))}}, mon(16, 30), Need{2, "base"}},

		// Rule 4: base need and trips.
		{"base need", nil, Inputs{}, mon(19, 0), Need{2, "base"}},
		{"a configured person away needs one shower", nil, Inputs{Events: []Event{ev("Persona1 a Roma", mon(18, 0), tue(10, 0))}}, mon(19, 0), Need{1, "trasferta"}},
		{"trip match is case-insensitive", nil, Inputs{Events: []Event{ev(" persona2 A milano", mon(18, 0), tue(10, 0))}}, mon(19, 0), Need{1, "trasferta"}},
		{"unknown person is not a trip", nil, Inputs{Events: []Event{ev("Persona3 a Roma", mon(18, 0), tue(10, 0))}}, mon(19, 0), Need{2, "base"}},
		{"title must be <Person> a <place>", nil, Inputs{Events: []Event{ev("Persona1 al mare", mon(18, 0), tue(10, 0))}}, mon(19, 0), Need{2, "base"}},
		{"trip that does not cover t", nil, Inputs{Events: []Event{ev("Persona1 a Roma", tue(18, 0), at(2026, 12, 23, 10, 0))}}, mon(19, 0), Need{2, "base"}},
		{"trip never raises the base", func(r *Rules) { r.BaseShowers = 0 }, Inputs{Events: []Event{ev("Persona1 a Roma", mon(18, 0), tue(10, 0))}}, mon(19, 0), Need{0, "trasferta"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			r := testRules(loc)
			if tc.mutate != nil {
				tc.mutate(&r)
			}
			if got := r.Floor(tc.t, tc.in); got != tc.want {
				t.Errorf("Floor(%v) = %+v, want %+v", tc.t, got, tc.want)
			}
		})
	}
}

// TestFloorWrappingDayWindow (review M17): a day window that wraps midnight belongs to the
// weekday it starts on. The night window is moved to 03:00-06:00 so that it does not interfere.
func TestFloorWrappingDayWindow(t *testing.T) {
	loc := rome(t)
	r := testRules(loc)
	r.Night = Window{Start: Clock{3, 0}, End: Clock{6, 0}}
	r.Day = Window{Start: Clock{22, 0}, End: Clock{2, 0}} // weekdays only, as in testRules
	at := func(d, h, m int) time.Time { return time.Date(2026, 12, d, h, m, 0, 0, loc) }
	if at(20, 12, 0).Weekday() != time.Sunday {
		t.Fatal("2026-12-20 should be a Sunday")
	}
	tests := []struct {
		name string
		t    time.Time
		want Need
	}{
		{"Monday 23:00, in the window started on Monday", at(21, 23, 0), Need{0, "giorno"}},
		{"Tuesday 01:59, still Monday's window", at(22, 1, 59), Need{0, "giorno"}},
		{"Tuesday 02:00, end excluded", at(22, 2, 0), Need{2, "base"}},
		{"Sunday 23:00, no window on Sunday", at(20, 23, 0), Need{2, "base"}},
		{"Monday 01:00, after Sunday's missing window", at(21, 1, 0), Need{2, "base"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := r.Floor(tc.t, Inputs{}); got != tc.want {
				t.Errorf("Floor(%v) = %+v, want %+v", tc.t, got, tc.want)
			}
		})
	}
}

// TestFloorTrainingAcrossMidnight covers a night that starts after midnight: a late training
// extends the day window past midnight, and the extension belongs to the previous date.
func TestFloorTrainingAcrossMidnight(t *testing.T) {
	loc := rome(t)
	r := testRules(loc)
	r.Night = Window{Start: Clock{0, 30}, End: Clock{6, 0}}
	in := Inputs{Events: []Event{{
		Title: "Allenamento",
		Start: time.Date(2026, 12, 21, 22, 0, 0, 0, loc),
		End:   time.Date(2026, 12, 22, 0, 15, 0, 0, loc),
	}}}
	tests := []struct {
		t    time.Time
		want Need
	}{
		{time.Date(2026, 12, 21, 23, 50, 0, 0, loc), Need{0, "allenamento"}},
		{time.Date(2026, 12, 22, 0, 10, 0, 0, loc), Need{0, "allenamento"}},
		{time.Date(2026, 12, 22, 0, 15, 0, 0, loc), Need{2, "base"}},
		{time.Date(2026, 12, 22, 0, 30, 0, 0, loc), Need{0, "notte"}},
	}
	for _, tc := range tests {
		if got := r.Floor(tc.t, in); got != tc.want {
			t.Errorf("Floor(%v) = %+v, want %+v", tc.t, got, tc.want)
		}
	}
}

// TestFloorDST checks that windows follow the wall clock on both transition days.
// In 2027 Europe/Rome moves to CEST on Sunday 28 March and back to CET on Sunday 31 October.
func TestFloorDST(t *testing.T) {
	loc := rome(t)
	r := testRules(loc)
	r.DayWeekdays = append(r.DayWeekdays, time.Sunday)

	spring := time.Date(2027, 3, 28, 0, 0, 0, 0, loc)
	autumn := time.Date(2027, 10, 31, 0, 0, 0, 0, loc)
	if spring.Weekday() != time.Sunday || autumn.Weekday() != time.Sunday {
		t.Fatalf("transition days are not Sundays: %v %v", spring.Weekday(), autumn.Weekday())
	}
	// Spring: 01:00 UTC is 03:00 CEST, the wall clock skips 02:00-02:59.
	if got := time.Date(2027, 3, 28, 1, 0, 0, 0, time.UTC).In(loc).Hour(); got != 3 {
		t.Fatalf("spring transition not where expected: 01:00 UTC is %d:00 local", got)
	}

	tests := []struct {
		name string
		t    time.Time
		want Need
	}{
		{"spring, before the jump", time.Date(2027, 3, 28, 0, 59, 0, 0, time.UTC), Need{0, "notte"}},      // 01:59 CET
		{"spring, after the jump", time.Date(2027, 3, 28, 1, 0, 0, 0, time.UTC), Need{0, "notte"}},        // 03:00 CEST
		{"spring, night last minute", time.Date(2027, 3, 28, 3, 59, 0, 0, time.UTC), Need{0, "notte"}},    // 05:59 CEST
		{"spring, night end", time.Date(2027, 3, 28, 4, 0, 0, 0, time.UTC), Need{2, "base"}},              // 06:00 CEST
		{"spring, day window start", time.Date(2027, 3, 28, 7, 0, 0, 0, time.UTC), Need{0, "giorno"}},     // 09:00 CEST
		{"spring, before day window", time.Date(2027, 3, 28, 6, 59, 0, 0, time.UTC), Need{2, "base"}},     // 08:59 CEST
		{"autumn, first 02:30", time.Date(2027, 10, 31, 0, 30, 0, 0, time.UTC), Need{0, "notte"}},         // 02:30 CEST
		{"autumn, second 02:30", time.Date(2027, 10, 31, 1, 30, 0, 0, time.UTC), Need{0, "notte"}},        // 02:30 CET
		{"autumn, night last minute", time.Date(2027, 10, 31, 4, 59, 0, 0, time.UTC), Need{0, "notte"}},   // 05:59 CET
		{"autumn, night end", time.Date(2027, 10, 31, 5, 0, 0, 0, time.UTC), Need{2, "base"}},             // 06:00 CET
		{"autumn, day window start", time.Date(2027, 10, 31, 8, 0, 0, 0, time.UTC), Need{0, "giorno"}},    // 09:00 CET
		{"autumn, day window end", time.Date(2027, 10, 31, 15, 0, 0, 0, time.UTC), Need{2, "base"}},       // 16:00 CET
		{"autumn, evening night start", time.Date(2027, 10, 31, 22, 0, 0, 0, time.UTC), Need{0, "notte"}}, // 23:00 CET
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := r.Floor(tc.t, Inputs{}); got != tc.want {
				t.Errorf("Floor(%v) = %+v, want %+v", tc.t.In(loc), got, tc.want)
			}
		})
	}
}

func TestFloorNilLocationIsUTC(t *testing.T) {
	r := testRules(nil)
	if got := r.Floor(time.Date(2026, 12, 21, 23, 30, 0, 0, time.UTC), Inputs{}); got != (Need{0, "notte"}) {
		t.Errorf("Floor with nil location = %+v, want night", got)
	}
}

func TestClockOn(t *testing.T) {
	loc := rome(t)
	got := Clock{9, 30}.On(2026, 12, 32, loc) // day 32 normalizes to 1 January
	want := time.Date(2027, 1, 1, 9, 30, 0, 0, loc)
	if !got.Equal(want) {
		t.Errorf("Clock.On = %v, want %v", got, want)
	}
}
