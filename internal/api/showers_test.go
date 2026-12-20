// ABOUTME: Exercises private schedule reads and reversible single-shower changes.
// ABOUTME: Uses synthetic windows and verifies preview and failure have no side effects.

package api

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/maroffo/acquacalda/internal/engine"
)

func TestManageShowers(t *testing.T) {
	h := newHarness(t)
	temp, inlet := 80.0, 15.0
	h.cache.SetCurrent(&engine.Decision{At: h.now, TankC: &temp, InletC: &inlet})
	const path = "/v1/shower-changes"
	list := func() engine.Agenda { return decode[engine.Agenda](t, h.do("GET", "/v1/showers", "")) }
	a := list()
	if len(a.Windows) < 2 || len(a.Changes) != 0 {
		t.Fatal("missing windows")
	}
	source := a.Windows[0]
	dest := a.Windows[1].Start
	if source.Remaining != 2 || !dest.After(source.End) {
		t.Fatalf("bad windows: %+v", a.Windows)
	}
	request := func(action string, n int, to time.Time) string {
		t.Helper()
		x := changeRequest{Action: action, Start: source.Start, End: source.End, Remaining: n, To: to}
		b, err := json.Marshal(x)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	for _, body := range []string{"{}", request("postpone", 2, time.Time{}), request("cancel", 2, dest), request("postpone", 2, source.Start), request("postpone", 2, h.now.Add(50*time.Hour)), `{"action":"restore","id":0}`} {
		if got := h.do("PUT", path, body); got.status != 400 {
			t.Fatalf("want 400 got %d", got.status)
		}
	}
	body := request("postpone", 2, dest)
	preview := decode[engine.ChangePlan](t, h.do("POST", path+"/preview", body))
	if preview.Target != 3 || preview.After != 1 || len(list().Changes) != 0 || h.changed.Load() != 0 {
		t.Fatalf("unexpected preview %+v", preview)
	}
	first := decode[engine.ChangePlan](t, h.do("PUT", path, body))
	if first.ID <= 0 || list().Windows[0].Remaining != 1 || list().Windows[1].Total != 3 || h.changed.Load() != 1 {
		t.Fatal("missing change")
	}
	if h.do("PUT", path, body).status != 409 {
		t.Fatal("stale edit applied twice")
	}
	if h.do("PUT", path, request("postpone", 1, dest)).status != 422 || len(list().Changes) != 1 {
		t.Fatal("impossible destination changed the source")
	}
	second := decode[engine.ChangePlan](t, h.do("PUT", path, request("cancel", 1, time.Time{})))
	if second.After != 0 || list().Windows[0].Remaining != 0 || h.changed.Load() != 2 {
		t.Fatal("cancel failed")
	}
	restore, _ := json.Marshal(changeRequest{Action: "restore", ID: first.ID})
	if h.do("PUT", path, string(restore)).status != 200 || h.do("PUT", path, string(restore)).status != 409 {
		t.Fatal("restore must apply exactly once")
	}
	a = list()
	if len(a.Changes) != 1 || a.Windows[0].Remaining != 1 || a.Windows[1].Total != 2 {
		t.Fatal("restore must undo both halves of only one change")
	}
	h.now = source.End
	if len(list().Changes) != 0 {
		t.Fatal("cancel did not expire")
	}
}

func TestCurrentShowerWindow(t *testing.T) {
	h := newHarness(t)
	h.now = hm(18, 30)
	a := decode[engine.Agenda](t, h.do("GET", "/v1/showers", ""))
	x := a.Windows[0]
	if x.Start.After(h.now) || !x.End.After(h.now) {
		t.Fatal("no current window")
	}
	body, _ := json.Marshal(changeRequest{Action: "cancel", Start: x.Start, End: x.End, Remaining: x.Remaining})
	decode[engine.ChangePlan](t, h.do("PUT", "/v1/shower-changes", string(body)))
	h.now = h.now.Add(time.Minute)
	next := decode[engine.Agenda](t, h.do("GET", "/v1/showers", ""))
	if next.Windows[0].Remaining != x.Remaining-1 {
		t.Fatal("current change missing")
	}
}

func TestExtraWithoutShowerChanges(t *testing.T) {
	h := newHarness(t)
	// A temporary extra in a low-need period can be ready even if the
	// ordinary floor later in the day exceeds the current tank capacity.
	h.srv.o.Config.Shower.BaseCount = 4
	h.cache.SetCurrent(&engine.Decision{At: h.now, TankC: f64(80), InletC: f64(15)})
	a := decode[engine.Agenda](t, h.do("GET", "/v1/showers", ""))
	at := a.Windows[0].Start.Add(-time.Hour)
	body, _ := json.Marshal(map[string]any{"count": 1, "at": at})
	x := decode[engine.ExtraPlan](t, h.do("POST", "/v1/extra-showers/preview", string(body)))
	if x.Total != 1 || x.Issue != "" || x.ReadyAt == nil {
		t.Fatalf("unrelated ordinary demand blocked an extra: %+v", x)
	}
}

func TestPostponeIntoLowNeed(t *testing.T) {
	h := newHarness(t)
	list := func() engine.Agenda { return decode[engine.Agenda](t, h.do("GET", "/v1/showers", "")) }
	w := list().Windows[0]
	req, _ := json.Marshal(changeRequest{Action: "postpone", Start: w.Start, End: w.End, Remaining: w.Remaining, To: w.End})
	save := func() response { return h.do("PUT", "/v1/shower-changes", string(req)) }
	if r := save(); r.status != 422 || decode[engine.ChangePlan](t, r).Issue != "stale" || len(list().Changes) != 0 {
		t.Fatal("stale move should leave the source intact")
	}
	h.cache.SetCurrent(&engine.Decision{At: h.now, TankC: f64(80), InletC: f64(15), Uncertain: true})
	plan := decode[engine.ChangePlan](t, save())
	if plan.Target != 1 || plan.Issue != "uncertain" || plan.ReadyAt != nil || len(list().Changes) != 1 {
		t.Fatal("expected a single shower without a readiness promise")
	}
	h.now = w.End
	if len(list().Changes) != 1 {
		t.Fatal("postponement expired with the original window")
	}
	h.now = w.End.Add(2 * time.Hour)
	if len(list().Changes) != 0 {
		t.Fatal("postponement has not expired")
	}
}

func TestConcurrentShowerConfirmation(t *testing.T) {
	h := newHarness(t)
	w := decode[engine.Agenda](t, h.do("GET", "/v1/showers", "")).Windows[0]
	req, _ := json.Marshal(changeRequest{Action: "cancel", Start: w.Start, End: w.End, Remaining: w.Remaining})
	results := make(chan int, 2)
	for range 2 {
		go func() { results <- h.do("PUT", "/v1/shower-changes", string(req)).status }()
	}
	ok := map[int]int{}
	for range 2 {
		ok[<-results]++
	}
	if ok[200] != 1 || ok[409] != 1 || h.changed.Load() != 1 {
		t.Fatalf("concurrent confirmation applied twice: %v", ok)
	}
}
