package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestAdminAccessAndDeliveryRetry(t *testing.T) {
	store, err := openUsageStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.db.Close()
	queue := newEventOutbox(store, "hidden-hook")
	now := time.Now().UTC().Add(-48 * time.Hour)
	for _, car := range []int{1, 2} {
		if err := queue.enqueue(event{carID: car, kind: lowBattery, observedAt: now, carName: "private-car", zone: time.UTC}); err != nil {
			t.Fatal(err)
		}
		key, n, err := queue.next(now)
		if err != nil || key == nil {
			t.Fatal(err)
		}
		n.LastError = "offline"
		if err = queue.complete(key, n, false, nil, now, "已过期"); err != nil {
			t.Fatal(err)
		}
	}
	cfg := config{adminPassword: "password-for-tests", store: store, outbox: queue, carIDs: map[int]bool{1: true}, reportZone: time.UTC}
	a := &adminServer{cfg: cfg, snapshots: func() ([]vehicleSnapshot, bool) {
		return []vehicleSnapshot{{id: 1, name: "allowed"}, {id: 2, name: "blocked"}}, true
	}}
	var cookie *http.Cookie
	run := func(method, path, body string, status int) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest(method, "https://test/admin/"+path, strings.NewReader(body))
		if cookie != nil {
			r.AddCookie(cookie)
		}
		if status != 403 {
			r.Header.Set("X-TeslaMate", "admin")
		}
		w := httptest.NewRecorder()
		a.ServeHTTP(w, r)
		if w.Code != status {
			t.Fatalf("%s: got %d want %d %s", path, w.Code, status, w.Body)
		}
		return w
	}
	run("GET", "api/overview", "", 401)
	run("POST", "login", `{"password":"wrong"}`, 401)
	w := run("POST", "login", `{"password":"password-for-tests"}`, 204)
	cookie = w.Result().Cookies()[0]
	if !cookie.Secure || !cookie.HttpOnly || cookie.SameSite != http.SameSiteStrictMode || cookie.Path != "/admin/" {
		t.Fatal("missing cookie protection")
	}
	w = run("GET", "api/overview", "", 200)
	if strings.Contains(w.Body.String(), "blocked") || !strings.Contains(w.Body.String(), "allowed") {
		t.Fatal(w.Body)
	}
	run("GET", "api/week?car=2", "", 400)
	run("GET", "api/week?car=1", "", 200)
	w = run("GET", "api/records", "", 200)
	var rows []deliveryRecord
	if json.Unmarshal(w.Body.Bytes(), &rows) != nil || len(rows) != 1 || rows[0].Error != "offline" || strings.Contains(w.Body.String(), "private-car") || strings.Contains(w.Body.String(), "hidden-hook") {
		t.Fatal(w.Body)
	}
	run("POST", "api/retry", `{"ID":2}`, 409)
	body := fmt.Sprintf(`{"ID":%d}`, rows[0].ID)
	run("POST", "api/retry", body, 403)
	run("POST", "api/retry", body, 204)
	run("POST", "api/retry", body, 409)
	key, item, err := queue.next(time.Now().Add(time.Second))
	if err != nil || key == nil || item.Requeued.IsZero() || item.CarID != 1 || !item.At.Equal(now) {
		t.Fatalf("bad requeued payload: %+v %v", item, err)
	}
	run("POST", "logout", "{}", 204)
	run("GET", "api/records", "", 401)
	a.cfg.adminPassword = ""
	run("GET", "", "", 404)
}

func TestMapTTLAndLongRouteStorage(t *testing.T) {
	store, err := openUsageStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.db.Close()
	p := &tripMapPages{zone: time.UTC, store: store, ttl: time.Hour}
	style := mapStyle{pages: p, lowWhKM: 150, highWhKM: 220}
	now := time.Now()
	r := sampleTripEvent(now, style).route
	for i := 0; i < 11; i++ {
		r.series = append(r.series, r.series...)
	}
	b, ok := p.button(r, nil, nil, [2]string{}, style)
	if !ok {
		t.Fatal("no link")
	}
	token := strings.TrimSuffix(strings.TrimPrefix(b.URL, "/trip-maps/"), "/")
	raw, found, err := store.readTripMap(token, now.Add(59*time.Minute), true)
	var got browserTrip
	if err != nil || !found || json.Unmarshal(raw, &got) != nil || len(got.Samples) != len(r.series) {
		t.Fatal("incomplete snapshot", err)
	}
	if _, found, _ = store.readTripMap(token, now.Add(61*time.Minute), false); found {
		t.Fatal("expired link works")
	}
}
