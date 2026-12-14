package main

import (
	"strings"
	"testing"
	"time"
)

func TestVehicleTelemetryAndOfflineQuery(t *testing.T) {
	tr := tracker{cars: make(map[int]*vehicle), trackTrips: true, trackLive: true}
	now := time.Now().UTC()
	apply := func(k, v string, retain bool) []event { return tr.apply(1, k, v, retain, now) }
	for k, v := range map[string]string{"state": "charging", "battery_level": "55", "charge_limit_soc": "80", "charger_voltage": "228", "charger_actual_current": "16", "locked": "true", "doors_open": "true", "driver_rear_door_open": "true", "tpms_pressure_fl": "2.6", "inside_temp": "22", "odometer": "5678", "geofence": "公司", "location": `{"latitude":31,"longitude":121}`} {
		apply(k, v, true)
	}
	apply("time_to_full_charge", "1", false)
	snap := func() ([]vehicleSnapshot, bool) { return []vehicleSnapshot{tr.cars[1].snapshot(nil)}, true }
	query := func(cmd string) feishuCard {
		return vehicleQueryCard(t.Context(), botCommand{name: cmd}, config{}, nil, nil, snap, now)
	}
	requireCardText(t, query("查车况"), "左后门未关", "已上锁", "2.60 bar", "22.0°C", "5678.0 km")
	requireCardText(t, query("查位置"), "公司", "导航到车辆")
	requireCardText(t, query("查充电"), "预计达到目标", "228 V", "16.0 A")
	apply("state", "offline", false)
	text := requireCardText(t, query("查充电"), "车辆离线")
	if strings.Contains(text, "预计达到目标") || strings.Contains(text, "充电中") {
		t.Fatal(text)
	}
	apply("state", "online", false)
	apply("state", "driving", false)
	apply("speed", "56", false)
	apply(activeRouteTopic, `{"destination":"测试目的地","energy_at_arrival":25}`, false)
	requireCardText(t, query("实时行程"), "测试目的地", "56 km/h", "25%")
	vehicles, _ := snap()
	if vehicles[0].route.live != tr.cars[1].active.live || vehicles[0].route.live == nil {
		t.Fatal("live map lost")
	}
}

func TestLoggerRecoveryAndSoftwareMilestones(t *testing.T) {
	tr := tracker{cars: make(map[int]*vehicle)}
	apply := func(field, value string, retained bool) []event {
		return tr.apply(1, field, value, retained, time.Now())
	}
	if len(apply("healthy", "false", true)) != 0 || len(apply("healthy", "false", false)) != 1 || len(apply("healthy", "false", false)) != 0 {
		t.Fatal("incorrect fault deduplication")
	}
	if items := apply("healthy", "true", false); len(items) != 1 || !items[0].recovered {
		t.Fatal(items)
	}
	apply("update_version", "2026.44", true)
	for _, s := range []struct {
		value    string
		retained bool
		n        int
	}{{"40", true, 0}, {"50", false, 1}, {"48", false, 0}, {"51", false, 0}, {"100", false, 1}, {"100", false, 0}} {
		if items := apply("download_perc", s.value, s.retained); len(items) != s.n {
			t.Fatalf("milestone %v: %v", s, items)
		}
	}
}

func TestMapCacheUsesRouteContent(t *testing.T) {
	style := mapStyle{lowWhKM: 150, highWhKM: 220}
	d := historicalDrive{id: 1, route: *sampleTripEvent(time.Now(), style).route}
	legs, _, levels := d.route.energyLegs(150, 220)
	key := historyKey(d, legs, levels)
	f := feishuImages{cache: &routeImageCache{images: map[[32]byte]cachedImage{key: {key: "cached", expires: time.Now().Add(time.Minute)}}}}
	if img, _, err := f.historyImage(t.Context(), d, legs, levels, style); err != nil || img != "cached" {
		t.Fatal(err)
	}
	legs[0].to.point.lon += .0001
	if key == historyKey(d, legs, levels) {
		t.Fatal("stale cache hit")
	}
}
