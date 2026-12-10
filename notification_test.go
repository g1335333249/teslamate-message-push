package main

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestQuietRoutingAndDigestWithoutPostgres(t *testing.T) {
	hours, err := parseQuietHours("23:00-07:00")
	if err != nil {
		t.Fatal(err)
	}
	q := quietPolicy{hours: hours, mode: "digest", cars: map[int]quietHours{2: {}}}
	night := time.Date(2026, 12, 1, 23, 0, 0, 0, time.UTC)
	for _, check := range []struct {
		kind string
		id   int
		when time.Time
		want string
	}{
		{driveStart, 1, night.Add(-time.Minute), ""},
		{driveStart, 1, night, "digest"},
		{driveStart, 1, night.Add(8*time.Hour - time.Minute), "digest"},
		{driveStart, 1, night.Add(8 * time.Hour), ""},
		{driveStart, 2, night, ""},
		{chargeInterrupted, 1, night, ""},
		{tirePressure, 1, night, ""},
		{standbyDrain, 1, night, ""},
	} {
		if got := q.action(check.kind, check.id, check.when); got != check.want {
			t.Errorf("%s on car %d at %s: got %q, want %q", check.kind, check.id, check.when, got, check.want)
		}
	}
	q.mode = "mute"
	if q.digestEnabled() || q.action(driveStart, 1, night) != "mute" {
		t.Fatal("mute mode should discard routine notifications")
	}
	dir := t.TempDir()
	store, err := openUsageStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	w := latestReport(daily, night.Add(11*time.Hour))
	for _, item := range []event{
		{kind: driveStart, carID: 1, observedAt: w.start},
		{kind: driveStart, carID: 1, observedAt: w.start},
		{kind: driveEnd, carID: 1, observedAt: w.end},
		{kind: driveStart, carID: 2, observedAt: night},
	} {
		if err := store.recordQuiet(item); err != nil {
			t.Fatal(err)
		}
	}
	if err := store.db.Close(); err != nil {
		t.Fatal(err)
	}
	store, err = openUsageStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer store.db.Close()
	selected := map[int]bool{1: true}
	totals, err := store.quietTotals(w, selected)
	if err != nil || len(totals) != 1 || totals[quietCount{1, driveStart}] != 2 {
		t.Fatalf("unexpected digest contents: %v, %v", totals, err)
	}
	deliveries := make(chan struct{}, 2)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		deliveries <- struct{}{}
		fmt.Fprint(w, `{"code":0}`)
	}))
	defer server.Close()
	for range 2 {
		if err := sendUsageReport(t.Context(), config{carIDs: selected}, store, nil, newFeishu(server.URL, ""), w); err != nil {
			t.Fatal(err)
		}
	}
	if len(deliveries) != 1 {
		t.Fatalf("expected one 10:00 summary, sent %d", len(deliveries))
	}
}

func TestStandbyDrainTracksAcrossSleepAndSeparatesSentry(t *testing.T) {
	store, err := openUsageStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.db.Close()
	start := time.Unix(1_800_000_000, 0)
	w := &sentryWatch{standby: true, minAge: 6 * time.Hour}
	w.apply("state", "online", true, start)
	w.apply("battery_level", "72", true, start)
	w.apply("battery_level", "70", false, start.Add(time.Hour))
	if got, err := w.commit(start.Add(time.Hour+sentryGrace), store, 1, 4); err != nil || got != nil {
		t.Fatalf("recorded a drop with unknown mode: %+v, %v", got, err)
	}
	w.apply("sentry_mode", "false", false, start.Add(time.Hour))
	w.apply(ratedRangeTopic, "350.5", false, start.Add(time.Hour+time.Second))
	w.apply("state", "asleep", false, start.Add(2*time.Hour))
	w.apply("sentry_mode", "", false, start.Add(2*time.Hour))
	w.apply("battery_level", "66", false, start.Add(5*time.Hour))
	w.apply(ratedRangeTopic, "330.5", false, start.Add(5*time.Hour+time.Second))
	if got, err := w.commit(start.Add(5*time.Hour+sentryGrace), store, 1, 4); err != nil || got != nil {
		t.Fatalf("alerted before minimum duration: %+v, %v", got, err)
	}
	w.apply(ratedRangeTopic, "325.9", false, start.Add(6*time.Hour))
	alert, err := w.commit(start.Add(7*time.Hour), store, 1, 4)
	if err != nil || alert == nil || alert.from != 70 || alert.to != 66 || alert.duration != 6*time.Hour ||
		alert.fromRangeKM == nil || *alert.fromRangeKM != 350.5 || alert.toRangeKM == nil || *alert.toRangeKM != 330.5 {
		t.Fatalf("wrong standby drop: %+v, %v", alert, err)
	}
	w.apply("battery_level", "64", false, start.Add(8*time.Hour))
	w.apply(ratedRangeTopic, "320.5", false, start.Add(8*time.Hour+time.Second))
	if got, err := w.commit(start.Add(8*time.Hour+sentryGrace), store, 1, 4); err != nil || got != nil {
		t.Fatalf("repeated alert for the same standby period: %+v, %v", got, err)
	}
	w.apply("battery_level", "62", false, start.Add(9*time.Hour))
	w.apply("sentry_mode", "true", false, start.Add(9*time.Hour+time.Second))
	if _, err := w.commit(start.Add(9*time.Hour+sentryGrace), store, 1, 4); err != nil {
		t.Fatal(err)
	}
	standby, err := store.parkingDrainTotals(start, start.Add(10*time.Hour), nil, standbyBucket)
	if err != nil || standby[1] != (parkingDrainTotal{points: 6, rangePoints: 6, rangeKM: -30}) {
		t.Fatalf("wrong standby totals: %v, %v", standby, err)
	}
	sentry, err := store.sentryTotals(start, start.Add(10*time.Hour), nil)
	if err != nil || len(sentry) != 0 {
		t.Fatalf("standby drop leaked into sentry totals: %v, %v", sentry, err)
	}
}

func TestHealthAlertsAndRecoveryDeduplicate(t *testing.T) {
	m := &healthMonitor{delay: 5 * time.Minute, items: make(map[string]healthFault)}
	start := time.Unix(1_800_000_000, 0)
	m.observe(healthMQTT, false, start)
	m.observe(healthMQTT, false, start.Add(4*time.Minute))
	if down, _ := m.pending(start.Add(5*time.Minute - time.Second)); len(down) != 0 || m.healthy("") {
		t.Fatalf("transient issue should be unready without alert: %v", down)
	}
	down, recovered := m.pending(start.Add(5 * time.Minute))
	if len(down) != 1 || len(recovered) != 0 {
		t.Fatalf("missing fault card at the threshold: %v, %v", down, recovered)
	}
	m.acknowledge(down)
	if down, _ := m.pending(start.Add(6 * time.Minute)); len(down) != 0 {
		t.Fatalf("fault card duplicated: %v", down)
	}
	m.observe(healthMQTT, true, start.Add(7*time.Minute))
	_, recovered = m.pending(start.Add(7 * time.Minute))
	if len(recovered) != 1 || !m.healthy("") || healthCard(recovered, start.Add(7*time.Minute)).Header.Template != "green" {
		t.Fatalf("incorrect recovery: %v", recovered)
	}
	m.acknowledge(recovered)
	if down, recovered := m.pending(start.Add(8 * time.Minute)); len(down)+len(recovered) != 0 {
		t.Fatalf("recovery card duplicated: %v, %v", down, recovered)
	}
}
