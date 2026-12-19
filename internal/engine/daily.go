// ABOUTME: Daily metered and simulated energy for the local calendar, including partial days.
// ABOUTME: Savings account for the change in stored heat relative to the always-on baseline.

package engine

import (
	"context"
	"time"

	"github.com/maroffo/acquacalda/internal/shadow"
	"github.com/maroffo/acquacalda/internal/store"
)

// Day starts at local midnight. Missing observations or simulation are null, not zero.
type Day struct {
	Day         time.Time `json:"day"`
	RealKWh     *float64  `json:"real_kwh"`
	RealEUR     *float64  `json:"real_eur"`
	ShadowKWh   *float64  `json:"shadow_kwh"`
	ShadowEUR   *float64  `json:"shadow_eur"`
	BaselineKWh *float64  `json:"baseline_kwh"`
	SavedKWh    *float64  `json:"saved_kwh"`
	SavedEUR    *float64  `json:"saved_eur"`
}

// Daily runs only the configured shadow and baseline.
func Daily(ctx context.Context, d Deps, from, to time.Time) (Result, error) {
	return evaluate(ctx, d, from, to, time.Time{}, []float64{d.Config.Tank.UsableFraction}, true)
}

func meterDays(samples []store.Sample, from, to time.Time, loc *time.Location, tariff float64) []Day {
	y, m, d := from.In(loc).Date()
	var days []Day
	i := 0
	for day := time.Date(y, m, d, 0, 0, 0, 0, loc); day.Before(to); day = day.AddDate(0, 0, 1) {
		row := Day{Day: day}
		end := day.AddDate(0, 0, 1)
		var wh float64
		observed := false
		for ; i+1 < len(samples) && samples[i].At.Before(end); i++ {
			s := samples[i]
			until := samples[i+1].At
			if capAt := s.At.Add(MaxSampleGap); until.After(capAt) {
				until = capAt
			}
			start := s.At
			if start.Before(day) {
				start = day
			}
			if until.After(end) {
				wh += s.PowerW * end.Sub(start).Hours()
				observed = true
				break
			}
			wh += s.PowerW * until.Sub(start).Hours()
			observed = true
		}
		if observed {
			row.RealKWh = finite(wh / 1000)
			row.RealEUR = finite(wh / 1000 * tariff)
		}
		days = append(days, row)
	}
	return days
}

func compareDays(days []Day, base, sim []shadow.Day, capacity, tariff float64) {
	var previous float64
	i := 0
	for j, s := range sim {
		for days[i].Day.Before(s.Day) {
			i++
		}
		row := &days[i]
		b := base[j]
		// Only the change since the preceding midnight belongs to this day.
		gap := capacity * (b.FinalC - s.FinalC)
		saved := (b.EnergyWh - s.EnergyWh - gap + previous) / 1000
		previous = gap
		row.ShadowKWh = finite(s.EnergyWh / 1000)
		row.ShadowEUR = finite(s.EnergyWh / 1000 * tariff)
		row.BaselineKWh = finite(b.EnergyWh / 1000)
		row.SavedKWh = finite(saved)
		row.SavedEUR = finite(saved * tariff)
	}
}
