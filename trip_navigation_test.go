package main

import (
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

func TestLiveTripShowsNavigationAndSpeed(t *testing.T) {
	store, err := openUsageStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.db.Close()
	start := coordinate{31.22, 121.47}
	next := coordinate{31.22, 121.472}
	bend := coordinate{31.221, 121.474}
	destination := coordinate{31.224, 121.476}
	changed := coordinate{31.226, 121.478}
	var calls atomic.Int32
	service := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		wantFrom, wantTo := start, destination
		if calls.Add(1) > 1 {
			wantFrom, wantTo = next, changed
		}
		q := r.URL.Query()
		if r.URL.Path != "/v5/direction/driving" || q.Get("key") != "test-web-key" || q.Get("show_fields") != "polyline" ||
			q.Get("origin") != mapLocation(gcj02(wantFrom)) || q.Get("destination") != mapLocation(gcj02(wantTo)) {
			t.Error("unexpected route planning request")
		}
		firstStep := mapLocation(gcj02(wantFrom)) + ";" + mapLocation(gcj02(bend))
		lastStep := mapLocation(gcj02(bend)) + ";" + mapLocation(gcj02(wantTo))
		fmt.Fprintf(w, `{"status":"1","route":{"paths":[{"steps":[{"polyline":%q},{"polyline":%q}]}]}}`, firstStep, lastStep)
	}))
	defer service.Close()

	pages := &tripMapPages{
		publicURL: "https://map.example.test", zone: time.UTC, store: store,
		amap: &browserAMap{key: "test-browser-key", securityCode: "test-js-secret"},
	}
	style := mapStyle{pages: pages, amap: &amapClient{baseURL: service.URL, key: "test-web-key"}, lowWhKM: 150, highWhKM: 220}
	tracker := tracker{cars: make(map[int]*vehicle), trackTrips: true, trackLive: true}
	at := time.Now().Add(-20 * time.Second)
	setNav := func(name string, point coordinate, offset time.Duration, retained bool) {
		payload := fmt.Sprintf(`{"destination":%q,"location":{"latitude":%f,"longitude":%f},
			"miles_to_arrival":2.5,"minutes_to_arrival":7.2,"energy_at_arrival":0,"error":null}`, name, point.lat, point.lon)
		tracker.apply(1, activeRouteTopic, payload, retained, at.Add(offset))
	}
	locate := func(point coordinate, offset time.Duration) {
		value := fmt.Sprintf(`{"latitude":%f,"longitude":%f}`, point.lat, point.lon)
		tracker.apply(1, "location", value, false, at.Add(offset))
	}
	tracker.apply(1, "state", "online", true, at)
	setNav("图书馆", destination, 0, true)
	tracker.apply(1, "state", "driving", false, at)
	locate(start, time.Second)
	tracker.apply(1, "speed", "0", false, at.Add(time.Second))
	notices := tracker.cars[1].notices(at.Add(driveGrace))
	if len(notices) != 1 || notices[0].kind != driveStart {
		t.Fatalf("missing trip start: %+v", notices)
	}
	link, ok := pages.button(notices[0].route, nil, nil, [2]string{}, style)
	if !ok {
		t.Fatal("missing map link")
	}
	mux := http.NewServeMux()
	pages.register(mux)
	read := func(query string) browserTrip {
		t.Helper()
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest(http.MethodGet, link.URL+"data.json"+query, nil))
		var view struct{ Route browserTrip }
		if err := json.Unmarshal(w.Body.Bytes(), &view); err != nil || w.Code != http.StatusOK {
			t.Fatalf("invalid route response: %d %s (%v)", w.Code, w.Body, err)
		}
		return view.Route
	}
	first := read("")
	nav := first.Navigation
	if first.Speed == nil || *first.Speed != 0 || nav == nil || nav.Name != "图书馆" ||
		nav.Destination == nil || nav.Destination.Point != browserPoint(destination) || nav.PathStatus != "ready" || len(nav.Path) != 3 ||
		nav.Minutes == nil || *nav.Minutes != 7.2 || nav.Arrival == nil || *nav.Arrival != 0 ||
		nav.RemainingKM == nil || math.Abs(*nav.RemainingKM-4.02336) > 0.000001 {
		t.Fatalf("wrong initial live data: %+v, navigation %+v", first, nav)
	}
	locate(next, 10*time.Second)
	tracker.apply(1, "speed", "48", false, at.Add(11*time.Second))
	moving := read("?map=amap")
	if moving.Speed == nil || *moving.Speed != 48 || moving.Navigation == nil || len(moving.Navigation.Path) == 0 || moving.Current == nil ||
		moving.Navigation.Destination.Point != browserPoint(gcj02(destination)) || moving.Current.Point != browserPoint(gcj02(next)) ||
		moving.Navigation.Path[0][1] <= gcj02(start).lon || calls.Load() != 1 {
		t.Fatalf("map did not advance along the cached route: %+v, navigation %+v", moving, moving.Navigation)
	}
	setNav("体育馆", changed, 12*time.Second, false)
	if fresh := read(""); fresh.Navigation == nil || fresh.Navigation.Name != "体育馆" || fresh.Navigation.Destination.Point != browserPoint(changed) || calls.Load() != 2 {
		t.Fatalf("old route survived a destination change: %+v", fresh.Navigation)
	}
	tracker.apply(1, activeRouteTopic, `{"error":"No active route available"}`, false, at.Add(13*time.Second))
	if canceled := read(""); canceled.Navigation != nil || canceled.Speed == nil {
		t.Fatalf("navigation cancellation affected live telemetry: %+v", canceled)
	}
	setNav("体育馆", changed, 14*time.Second, false)
	tracker.apply(1, "state", "online", false, at.Add(15*time.Second))
	tracker.cars[1].notices(at.Add(15*time.Second + driveGrace))
	if ended := read(""); ended.State != "ended" || ended.Navigation != nil || ended.Speed != nil {
		t.Fatalf("completed map included live telemetry: %+v", ended)
	}
}
