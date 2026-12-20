// ABOUTME: Exercises the authenticated forecast and opt-in shower preview comparisons.
// ABOUTME: Confirms that generating alternatives never writes the schedule or tank.

package api

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/maroffo/acquacalda/internal/engine"
)

func TestForecastAPI(t *testing.T) {
	h := newHarness(t)
	get := func() engine.Forecast {
		t.Helper()
		r := h.do("GET", "/v1/forecast", "")
		if r.status != 200 {
			t.Fatalf("forecast status %d", r.status)
		}
		return decode[engine.Forecast](t, r)
	}
	if f := get(); f.Issue != "stale" || f.Current != nil {
		t.Fatal("expected unavailable estimate")
	}
	h.cache.SetCurrent(&engine.Decision{At: h.now, TankC: f64(65), InletC: f64(15)})
	f := get()
	if f.Current == nil || f.Proposed != nil || len(f.Current.Points) < 289 || f.To.Sub(f.From) != 24*time.Hour {
		t.Fatal("expected a full day of regular decisions")
	}
	list := func() engine.Agenda { return decode[engine.Agenda](t, h.do("GET", "/v1/showers", "")) }
	w := list().Windows[0]
	type response struct {
		Forecast *engine.Forecast `json:"forecast"`
	}
	check := func(path, body string) *engine.Forecast {
		t.Helper()
		if decode[response](t, h.do("POST", path, body)).Forecast != nil {
			t.Fatal("unexpected comparison without opt-in")
		}
		got := decode[response](t, h.do("POST", path+"?forecast=24h", body)).Forecast
		if got == nil || got.Current == nil || got.Proposed == nil || got.Current.EUR != f.Current.EUR {
			t.Fatal("missing comparison against the confirmed plan")
		}
		return got
	}
	extra := check("/v1/extra-showers/preview", `{"count":1}`)
	if extra.Proposed.Points[0].Need != extra.Current.Points[0].Need+1 {
		t.Fatal("extra not projected")
	}
	for _, action := range []string{"cancel", "postpone"} {
		req := changeRequest{Action: action, Start: w.Start, End: w.End, Remaining: w.Remaining}
		arrival := 0
		if action == "postpone" {
			arrival = 1
			req.To = w.End
		}
		body, _ := json.Marshal(req)
		change := check("/v1/shower-changes/preview", string(body))
		needs := map[int64]int{}
		for _, x := range change.Proposed.Points {
			needs[x.At.Unix()] = x.Need
		}
		if needs[w.Start.Unix()] != w.Total-1 || needs[w.End.Unix()] != arrival {
			t.Fatal("wrong change at source or destination")
		}
	}
	saved, err := h.store.LatestEstimate(t.Context())
	if err != nil || !saved.At.IsZero() || len(list().Changes) != 0 || h.changed.Load() != 0 || get().Current.Points[0].Need != f.Current.Points[0].Need {
		t.Fatal("forecast mutated service data")
	}
}
