package main

import (
	"bytes"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestPersonalCopyScopeAndConflict(t *testing.T) {
	c := testHub(t)
	c.carIDs = map[int]bool{1: true, 2: true}
	call := func(id, body string, code int) string {
		method := "GET"
		if body != "" {
			method = "POST"
		}
		req := httptest.NewRequest(method, "/admin/api/personal?car="+id, strings.NewReader(body))
		w := httptest.NewRecorder()
		personalAPI(w, req, c)
		if w.Code != code {
			t.Fatalf("%d instead of %d: %s", w.Code, code, w.Body.String())
		}
		return w.Body.String()
	}
	call("1", "", 403)
	c.prefs.Flags["personalSync"] = true
	call("3", "", 403)
	call("1", `{"Data":{"password":"no"}}`, 400)
	data := `{"Revision":0,"Data":{"stars":[17]}}`
	call("1", data, 200)
	call("1", data, 409)
	if !strings.Contains(call("1", "", 200), "[17]") || strings.Contains(call("2", "", 200), "[17]") {
		t.Fatal("invalid restore scope")
	}
}

func TestActivityBoundaryAndPrivacy(t *testing.T) {
	c := testHub(t)
	now := time.Now()
	km, minutes := 11.1, 45.0
	car := vehicleSnapshot{id: 1, state: "driving", route: &tripMap{started: now}, nav: &activeNavigation{name: "sensitive destination", km: &km, minutes: &minutes}}
	d := activityDevice{Mode: "driving", Session: now.Unix(), Car: 1}
	raw, end := activityPayload(d, car, c, now)
	if end || !json.Valid(raw) || bytes.Contains(raw, []byte("sensitive")) || !bytes.Contains(raw, []byte("11.1 km")) {
		t.Fatal(string(raw))
	}
	c.prefs.Flags["privacy"] = true
	raw, end = activityPayload(d, car, c, now)
	if end || bytes.Contains(raw, []byte("11.1 km")) {
		t.Fatal(string(raw))
	}
	car.route.started = now.Add(time.Minute)
	if _, end = activityPayload(d, car, c, now); !end {
		t.Fatal("new trip inherited old activity")
	}
	car.state = "online"
	if _, end = activityPayload(d, car, c, now); !end {
		t.Fatal("finished trip not ended")
	}
	a := adminServer{}
	w := httptest.NewRecorder()
	a.activityRegister(w, httptest.NewRequest("POST", "/", strings.NewReader(`{"ID":"68681883-a01b-4c54-a263-9d852edbf249","Token":"abcd","Car":1}`)), c)
	if w.Code != 403 {
		t.Fatal(w.Code)
	}
}
func TestJournalCacheSurvivesMemoryReset(t *testing.T) {
	c := testHub(t)
	now := time.Now()
	items := []driveSample{{historicalDrive: historicalDrive{carID: 1, id: 2, start: now}}}
	key := items[0].stop(false).storeKey()
	if err := putExtra(c.store, key, cachedStop{"道路", now.Add(time.Minute)}); err != nil {
		t.Fatal(err)
	}
	restoreStops(c.store, items, now)
	if items[0].origin != "道路" {
		t.Fatal("cache miss")
	}
	items[0].origin = "家"
	restoreStops(c.store, items, now)
	if items[0].origin != "家" {
		t.Fatal("database value overwritten")
	}
	items[0].origin = ""
	restoreStops(c.store, items, now.Add(2*time.Minute))
	if items[0].origin != "" {
		t.Fatal("cache expired")
	}
}
func TestLinkedJourneyExpenses(t *testing.T) {
	c := testHub(t)
	for i, trip := range []int{2, 3} {
		if err := putExtra(c.store, carPrefix("expense", 1)+string(rune('a'+i)), expense{Trip: trip, Amount: 4, Car: 1}); err != nil {
			t.Fatal(err)
		}
	}
	c.carIDs = map[int]bool{1: true}
	a := adminServer{}
	w := httptest.NewRecorder()
	a.financeAPI(w, httptest.NewRequest("GET", "/?car=1&from=2026-01-01&to=2026-01-05&linked=2", nil), c)
	var f finance
	if err := json.Unmarshal(w.Body.Bytes(), &f); err != nil || len(f.Expenses) != 1 || f.Expenses[0].Trip != 2 {
		t.Fatal(w.Code, w.Body.String())
	}
}
