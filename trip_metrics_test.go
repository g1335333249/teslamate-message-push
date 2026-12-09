package main

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestTripMetricsUsesLateEndpointAndLiveSpeed(t *testing.T) {
	start := time.Unix(1000, 0)
	tracker := tracker{cars: make(map[int]*vehicle), trackTrips: true}
	step := func(at time.Duration, field, value string, retained bool) {
		tracker.apply(1, field, value, retained, start.Add(at))
	}
	step(-time.Second, "state", "online", true)
	step(-time.Second, "battery_level", "82", true)
	step(-time.Second, "rated_battery_range_km", "421.2", true)
	step(-time.Second, "odometer", "100", true)
	step(-time.Second, "speed", "91", false)
	step(0, "state", "driving", false)
	step(time.Second, "speed", "52", false)
	step(2*time.Second, "speed", "299", true)
	step(4*time.Minute, "speed", "87", false)
	step(5*time.Minute, "speed", "NaN", false)
	step(10*time.Minute, "state", "online", false)
	step(10*time.Minute+time.Second, "battery_level", "77", false)
	step(10*time.Minute+time.Second, "rated_battery_range_km", "399.0", false)
	step(10*time.Minute+time.Second, "odometer", "109.5", false)
	card := tracker.cars[1].notices(start.Add(10*time.Minute + driveGrace))
	if len(card) != 1 || card[0].kind != driveEnd || card[0].tripMetrics == nil || *card[0].battery != 77 {
		t.Fatalf("missing completed trip with late battery reading: %+v", card)
	}
	body, err := json.Marshal(tripMetricRows(*card[0].tripMetrics, card[0].route, 0))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"本次耗电", "82% → 77%", "5 个百分点", "421.2 → 399.0 km", "减少 22.2 km", "平均时速", "57.0 km/h", "最高时速", "91 km/h"} {
		if !strings.Contains(string(body), want) {
			t.Errorf("card missing %q: %s", want, body)
		}
	}
}

func TestPartialTripDoesNotInventStartingMetrics(t *testing.T) {
	start := time.Unix(1000, 0)
	tracker := tracker{cars: make(map[int]*vehicle), trackTrips: true}
	tracker.apply(1, "battery_level", "77", true, start)
	tracker.apply(1, "state", "driving", true, start)
	tracker.apply(1, "speed", "65", false, start.Add(time.Second))
	tracker.apply(1, "state", "online", false, start.Add(time.Minute))
	items := tracker.cars[1].notices(start.Add(time.Minute + driveGrace))
	if len(items) != 1 || items[0].tripMetrics == nil {
		t.Fatalf("missing partial drive end: %+v", items)
	}
	m := items[0].tripMetrics
	if m.start.battery != nil || m.start.ratedRangeKM != nil || m.averageSpeed != nil || m.maxSpeed == nil || *m.maxSpeed != 65 {
		t.Fatalf("partial trip exposed unsupported metrics: %+v", m)
	}
}
