// ABOUTME: How many showers must be ready at an instant, from the low-need windows, the at-home switch and the calendar
// ABOUTME: Pure functions evaluated on the wall clock of the configured location, so they follow daylight saving time

// Package schedule computes the shower floor: the number of showers that must be ready at an
// instant. Windows are wall-clock times in Rules.Location and may wrap midnight; every interval
// is half-open, [Start, End).
package schedule

import (
	"slices"
	"strings"
	"time"
)

// Reasons attached to a Need, shown to the user.
const (
	ReasonVacation = "vacanza"
	ReasonNight    = "notte"
	ReasonDay      = "giorno"
	ReasonTraining = "allenamento"
	ReasonTrip     = "trasferta"
	ReasonBase     = "base"
)

// Clock is a wall-clock time of day.
type Clock struct{ Hour, Minute int }

func (c Clock) minutes() int { return c.Hour*60 + c.Minute }

// On is the instant at which the wall clock shows c on the given date in loc. Out-of-range days
// normalize as in time.Date; a wall time skipped by daylight saving resolves as time.Date does.
func (c Clock) On(year int, month time.Month, day int, loc *time.Location) time.Time {
	return time.Date(year, month, day, c.Hour, c.Minute, 0, 0, loc)
}

func clockOf(local time.Time) Clock { return Clock{local.Hour(), local.Minute()} }

// Window is a daily wall-clock window [Start, End). End before Start wraps midnight;
// Start equal to End is an empty window.
type Window struct{ Start, End Clock }

func (w Window) contains(c Clock) bool {
	m, s, e := c.minutes(), w.Start.minutes(), w.End.minutes()
	if s <= e {
		return s <= m && m < e
	}
	return m >= s || m < e
}

// Event is a calendar event as received from the app or an imported file.
type Event struct {
	Title      string
	Start, End time.Time
}

// Interval is a half-open time range [Start, End).
type Interval struct{ Start, End time.Time }

// Contains reports whether t lies in [Start, End).
func (iv Interval) Contains(t time.Time) bool {
	return !t.Before(iv.Start) && t.Before(iv.End)
}

func (e Event) covers(t time.Time) bool { return Interval{e.Start, e.End}.Contains(t) }

// Rules are the household settings, all from configuration.
type Rules struct {
	Location         *time.Location // wall clock of the windows; nil means UTC
	Night            Window         // low-need window every day
	Day              Window         // low-need window on DayWeekdays, unless at home
	DayWeekdays      []time.Weekday
	BaseShowers      int      // showers to keep ready outside low-need windows
	VacationTitle    string   // an event whose title starts with this means everybody is away
	TrainingKeywords []string // an event containing one of these may extend the day window
	People           []string // an event titled "<Person> a <place>" means that person is away
}

// Extra reserves a total number of showers for a single time window.
// Created and Retired control what a replay knew at the time of each decision.
type Extra struct {
	Created time.Time `json:"created"`
	Start   time.Time `json:"start"`
	End     time.Time `json:"end"`
	Retired time.Time `json:"-"`
	Count   int       `json:"count"`
	Target  int       `json:"target"`
}

func (x Extra) Known(at time.Time) bool {
	return !at.Before(x.Created) && at.Before(x.End) && (x.Retired.IsZero() || at.Before(x.Retired))
}

// Inputs are the facts that change over time: calendar events and the at-home switch.
type Inputs struct {
	Changes []Change
	Extras  []Extra
	Events  []Event
	AtHome  []Interval // periods with the at-home switch on
}

// Need is the shower floor at an instant and the rule that set it.
type Need struct {
	Showers int
	Reason  string
}

// Loc is the location the windows are evaluated in.
func (r Rules) Loc() *time.Location {
	if r.Location == nil {
		return time.UTC
	}
	return r.Location
}

// Floor is the number of showers that must be ready at t. The first matching rule wins:
// vacation, night window, day window (with the training extension), then the base need,
// reduced to one shower while a configured person is away. The result is never above
// max(BaseShowers, 0); the policy relies on that bound to cut its horizon scan short.
func (r Rules) Floor(t time.Time, in Inputs) Need {
	if r.onVacation(t, in.Events) {
		return Need{0, ReasonVacation}
	}
	local := t.In(r.Loc())
	if r.Night.contains(clockOf(local)) {
		return Need{0, ReasonNight}
	}
	if reason, ok := r.dayWindow(t, local, in); ok {
		return Need{0, reason}
	}
	if r.someoneAway(t, in.Events) {
		return Need{min(1, r.BaseShowers), ReasonTrip}
	}
	return Need{r.BaseShowers, ReasonBase}
}

func (r Rules) onVacation(t time.Time, events []Event) bool {
	if r.VacationTitle == "" {
		return false
	}
	for _, e := range events {
		if e.covers(t) && hasPrefixFold(e.Title, r.VacationTitle) {
			return true
		}
	}
	return false
}

func (r Rules) someoneAway(t time.Time, events []Event) bool {
	for _, e := range events {
		if !e.covers(t) {
			continue
		}
		for _, person := range r.People {
			if hasPrefixFold(e.Title, person+" a ") {
				return true
			}
		}
	}
	return false
}

// dayWindow reports whether t falls in the day window, or in its training extension, of its own
// date or of the previous date (a window or an extension can run past midnight).
func (r Rules) dayWindow(t, local time.Time, in Inputs) (string, bool) {
	if r.Day.Start == r.Day.End || len(r.DayWeekdays) == 0 {
		return "", false
	}
	for _, iv := range in.AtHome {
		if iv.Contains(t) {
			return "", false
		}
	}
	loc := local.Location()
	y, m, d := local.Date()
	for back := range 2 {
		day := d - back
		if !slices.Contains(r.DayWeekdays, time.Date(y, m, day, 12, 0, 0, 0, loc).Weekday()) {
			continue
		}
		start := r.Day.Start.On(y, m, day, loc)
		if t.Before(start) {
			continue
		}
		end := r.Day.End.On(y, m, day, loc)
		if !end.After(start) {
			end = r.Day.End.On(y, m, day+1, loc)
		}
		if t.Before(end) {
			return ReasonDay, true
		}
		if t.Before(r.trainingEnd(start, end, in.Events)) {
			return ReasonTraining, true
		}
	}
	return "", false
}

// trainingEnd is the end of the day window extended by training: the earliest End among
// training events starting on the window's date whose End is after dayEnd and not after the
// next night start. Without such events it returns dayEnd.
func (r Rules) trainingEnd(dayStart, dayEnd time.Time, events []Event) time.Time {
	loc := dayStart.Location()
	ey, em, ed := dayEnd.Date()
	nightStart := r.Night.Start.On(ey, em, ed, loc)
	if nightStart.Before(dayEnd) {
		nightStart = r.Night.Start.On(ey, em, ed+1, loc)
	}
	sy, sm, sd := dayStart.Date()
	ext := dayEnd
	for _, e := range events {
		if !e.End.After(dayEnd) || e.End.After(nightStart) {
			continue
		}
		if ext.After(dayEnd) && !e.End.Before(ext) {
			continue
		}
		if y, m, d := e.Start.In(loc).Date(); y != sy || m != sm || d != sd {
			continue
		}
		if r.isTraining(e.Title) {
			ext = e.End
		}
	}
	return ext
}

func (r Rules) isTraining(title string) bool {
	lower := strings.ToLower(title)
	for _, k := range r.TrainingKeywords {
		if k != "" && strings.Contains(lower, strings.ToLower(k)) {
			return true
		}
	}
	return false
}

// hasPrefixFold reports whether the trimmed title starts with prefix, ignoring case.
func hasPrefixFold(title, prefix string) bool {
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(title)), strings.ToLower(prefix))
}
