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

func TestNotificationRetrySurvivesRestart(t *testing.T) {
	dir := t.TempDir()
	open := func() *usageStore {
		s, err := openUsageStore(dir)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	store := open()
	now := time.Now().UTC()
	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var message feishuMessage
		if err := json.NewDecoder(r.Body).Decode(&message); err != nil {
			t.Error(err)
		}
		calls++
		if calls == 1 {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		if message.Card == nil || !strings.Contains(message.Card.Elements[0].Notes[0].Content, "延迟投递") {
			t.Error("missing delayed delivery label")
		}
		fmt.Fprint(w, `{"code":0}`)
	}))
	defer server.Close()
	bot := newFeishu(server.URL+"/private-hook", "secret")
	cfg := config{reportZone: time.UTC}
	q := newEventOutbox(store, bot.webhook)
	item := event{kind: lowBattery, carID: 1, observedAt: now, zone: time.UTC}
	if err := q.enqueue(item); err != nil {
		t.Fatal(err)
	}
	key, n, err := q.next(now)
	if err != nil || key == nil {
		t.Fatal(err)
	}
	digest, err := q.deliver(t.Context(), key, &n, cfg, nil, bot)
	if digest || err == nil {
		t.Fatal("expected a rejected delivery")
	}
	if err := q.finish(key, n, false, err, now); err != nil {
		t.Fatal(err)
	}
	if err := store.db.Close(); err != nil {
		t.Fatal(err)
	}
	store = open()
	defer store.db.Close()
	if k, _, e := newEventOutbox(store, "different group").next(now.Add(time.Hour)); k != nil || e != nil {
		t.Fatal("wrong group could see queue")
	}
	q = newEventOutbox(store, bot.webhook)
	if k, _, e := q.next(now); k != nil || e != nil {
		t.Fatal("early retry")
	}
	key, n, err = q.next(now.Add(time.Minute))
	if err != nil || key == nil || n.Failures != 1 || !strings.Contains(n.LastError, "403") || strings.Contains(n.LastError, "private-hook") {
		t.Fatalf("bad failure record %+v", n)
	}
	digest, err = q.deliver(t.Context(), key, &n, cfg, nil, bot)
	if err != nil || digest {
		t.Fatalf("retry %v", err)
	}
	if err = q.finish(key, n, false, nil, now); err != nil {
		t.Fatal(err)
	}
	if k, _, e := q.next(now.Add(time.Hour)); k != nil || e != nil {
		t.Fatal("acknowledged event remains queued")
	}
}

func TestQueuedTripAndChargeRoundTrip(t *testing.T) {
	style := mapStyle{lowWhKM: 150, highWhKM: 220}
	now := time.Now().UTC()
	trip := sampleTripEvent(now, style)
	start, end := 80, 73
	trip.tripMetrics = &tripMetrics{start: tripReadings{battery: &start}, end: tripReadings{battery: &end}}
	charge := event{kind: chargeEnd, charge: &chargeSummary{status: "Stopped", from: &end, to: &end, target: &start}}
	for _, e := range []event{trip, charge} {
		b, err := json.Marshal(queuePayload(e))
		if err != nil {
			t.Fatal(err)
		}
		var saved queuedNotification
		if err = json.Unmarshal(b, &saved); err != nil {
			t.Fatal(err)
		}
		got := saved.event(config{}, nil)
		if e.charge != nil {
			if !got.charge.interrupted() {
				t.Fatal("charge lost stopped state")
			}
		} else if got.route == nil || len(got.route.legs) != len(e.route.legs) || !got.route.first.at.Equal(e.route.first.at) || *got.tripMetrics.end.battery != end || got.route.legs[0].km != e.route.legs[0].km {
			t.Fatal("trip did not survive queue round trip")
		}
	}
}

func TestOutboxQuietAndVehicleFilter(t *testing.T) {
	s, err := openUsageStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.db.Close()
	q := newEventOutbox(s, "test")
	now := time.Date(2026, 12, 15, 1, 0, 0, 0, time.UTC)
	cfg := config{reportZone: time.UTC, carIDs: map[int]bool{1: true}, quiet: quietPolicy{mode: "digest", hours: quietHours{start: 0, end: 120, enabled: true}}}
	for _, id := range []int{1, 2} {
		if err := q.enqueue(event{kind: updateAvailable, observedAt: now, carID: id}); err != nil {
			t.Fatal(err)
		}
		key, n, e := q.next(now)
		if e != nil {
			t.Fatal(e)
		}
		digest, e := q.deliver(t.Context(), key, &n, cfg, nil, feishu{})
		if e != nil || digest != (id == 1) {
			t.Fatal("wrong quiet handling")
		}
		if err := q.finish(key, n, digest, nil, now); err != nil {
			t.Fatal(err)
		}
	}
	totals, e := s.quietTotals(reportWindow{start: now, end: now.Add(time.Hour)}, nil)
	if e != nil || len(totals) != 1 || totals[quietCount{1, updateAvailable}] != 1 {
		t.Fatalf("quiet counts %v %v", totals, e)
	}
}
