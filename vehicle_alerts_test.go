package main

import (
	"slices"
	"testing"
	"time"
)

func TestParkingSafetyWaitsAndDeduplicates(t *testing.T) {
	delay := 5 * time.Minute
	tracker := tracker{cars: make(map[int]*vehicle), parkingDelay: delay}
	now := time.Unix(1_800_000_000, 0)
	tracker.apply(1, "state", "online", true, now)
	tracker.apply(1, "locked", "false", true, now)
	car := tracker.cars[1]
	if got := car.notices(now.Add(delay)); len(got) != 0 {
		t.Fatalf("retained readings produced a warning: %+v", got)
	}
	now = now.Add(10 * time.Minute)
	tracker.apply(1, "state", "driving", false, now)
	tracker.apply(1, "is_user_present", "true", false, now)
	tracker.apply(1, "state", "online", false, now)
	if got := car.notices(now.Add(delay)); len(got) != 0 {
		t.Fatalf("warned with a person present: %+v", got)
	}
	now = now.Add(10 * time.Minute)
	tracker.apply(1, "is_user_present", "false", false, now)
	tracker.apply(1, "windows_open", "true", false, now)
	tracker.apply(1, "state", "asleep", false, now.Add(time.Minute))
	if got := car.notices(now.Add(delay - time.Second)); len(got) != 0 {
		t.Fatalf("warned before the delay: %+v", got)
	}
	got := car.notices(now.Add(delay))
	if len(got) != 1 || got[0].kind != parkingSafety || !slices.Equal(got[0].parking, []string{"车辆未锁", "车窗未关"}) {
		t.Fatalf("missing parking warning: %+v", got)
	}
	now = now.Add(delay + time.Minute)
	tracker.apply(1, "windows_open", "false", false, now)
	tracker.apply(1, "windows_open", "true", false, now)
	if got := car.notices(now.Add(delay)); len(got) != 0 {
		t.Fatalf("sent a second warning for the same stop: %+v", got)
	}
	now = now.Add(delay + time.Minute)
	tracker.apply(1, "state", "driving", false, now)
	tracker.apply(1, "state", "online", false, now)
	tracker.apply(1, "windows_open", "false", false, now)
	tracker.apply(1, "locked", "true", false, now.Add(delay-time.Second))
	if got := car.notices(now.Add(delay)); len(got) != 0 {
		t.Fatalf("sent a warning after the car was secured: %+v", got)
	}
	tracker.apply(1, "locked", "false", false, now.Add(delay+time.Second))
	if got := car.notices(now.Add(2*delay + time.Second)); len(got) != 1 || got[0].kind != parkingSafety {
		t.Fatalf("next parking session was suppressed: %+v", got)
	}
}

func TestChargingSummaryUsesFinalReadings(t *testing.T) {
	for _, tc := range []struct {
		name, status, battery string
		afterState            bool
		scheduled, unplugged  bool
		interrupted, complete bool
	}{
		{name: "completed", status: "Complete", battery: "80", afterState: true, complete: true},
		{name: "at target", status: "Stopped", battery: "80", complete: true},
		{name: "no power", status: "NoPower", battery: "63", afterState: true, interrupted: true},
		{name: "stopped early", status: "Stopped", battery: "63", interrupted: true},
		{name: "scheduled", status: "NoPower", battery: "63", afterState: true, scheduled: true},
		{name: "unplugged", status: "Stopped", battery: "63", unplugged: true},
		{name: "old state", battery: "63"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tracker := tracker{cars: make(map[int]*vehicle), trackCharges: true}
			start := time.Unix(1_800_000_000, 0)
			end := start.Add(time.Hour)
			tracker.apply(1, "state", "online", true, start)
			tracker.apply(1, "battery_level", "42", true, start)
			tracker.apply(1, ratedRangeTopic, "210.5", true, start)
			tracker.apply(1, "charge_limit_soc", "80", true, start)
			tracker.apply(1, "charging_state", "Stopped", true, start)
			tracker.apply(1, "charge_energy_added", "0", false, start)
			startEvents := tracker.apply(1, "state", "charging", false, start)
			if len(startEvents) != 1 || startEvents[0].kind != chargeStart || !startEvents[0].occurredAt.Equal(start) ||
				startEvents[0].ratedRangeKM == nil || *startEvents[0].ratedRangeKM != 210.5 {
				t.Fatalf("charge start missing time or range: %+v", startEvents)
			}
			tracker.apply(1, "charge_energy_added", "14.2", false, end.Add(-time.Minute))
			if tc.status != "" && !tc.afterState {
				tracker.apply(1, "charging_state", tc.status, false, end.Add(-time.Second))
			}
			tracker.apply(1, "state", "online", false, end)
			if tc.status != "" && tc.afterState {
				tracker.apply(1, "charging_state", tc.status, false, end.Add(time.Second))
			}
			tracker.apply(1, "battery_level", tc.battery, false, end.Add(time.Second))
			tracker.apply(1, ratedRangeTopic, "315.5", false, end.Add(2*time.Second))
			tracker.apply(1, "charge_energy_added", "0", false, end.Add(time.Second))
			if tc.scheduled {
				tracker.apply(1, "scheduled_charging_start_time", end.Add(time.Hour).Format(time.RFC3339), false, end.Add(time.Second))
			}
			if tc.unplugged {
				tracker.apply(1, "plugged_in", "false", false, end.Add(time.Second))
			}
			car := tracker.cars[1]
			if got := car.notices(end.Add(time.Second)); len(got) != 0 {
				t.Fatalf("reported before final telemetry: %+v", got)
			}
			got := car.notices(end.Add(vehicleAlertGrace))
			if len(got) != 1 || got[0].kind != chargeEnd || got[0].charge == nil {
				t.Fatalf("missing charging summary: %+v", got)
			}
			summary := got[0].charge
			if summary.interrupted() != tc.interrupted || summary.reachedTarget() != tc.complete || summary.status != tc.status {
				t.Errorf("wrong charging classification: %+v", summary)
			}
			if summary.from == nil || *summary.from != 42 || summary.added == nil || *summary.added != 14.2 || summary.duration != time.Hour {
				t.Errorf("wrong charging metrics: %+v", summary)
			}
			if !summary.start.Equal(start) || !summary.end.Equal(end) || summary.startRangeKM == nil || *summary.startRangeKM != 210.5 ||
				summary.endRangeKM == nil || *summary.endRangeKM != 315.5 {
				t.Errorf("wrong charging range or event time: %+v", summary)
			}
			if got := car.notices(end.Add(time.Minute)); len(got) != 0 {
				t.Fatalf("repeated charging summary: %+v", got)
			}
		})
	}
}

func TestTireWarningsGroupWheelsAndUseLatestPressure(t *testing.T) {
	tracker := tracker{cars: make(map[int]*vehicle)}
	now := time.Unix(1_800_000_000, 0)
	tracker.apply(1, "tpms_soft_warning_fr", "true", true, now)
	car := tracker.cars[1]
	if got := car.notices(now.Add(vehicleAlertGrace)); len(got) != 0 {
		t.Fatalf("retained warning generated a card: %+v", got)
	}
	now = now.Add(time.Minute)
	tracker.apply(1, "tpms_soft_warning_fl", "true", false, now)
	tracker.apply(1, "tpms_soft_warning_rr", "true", false, now.Add(time.Second))
	tracker.apply(1, "tpms_pressure_fl", "2.25", false, now.Add(2*time.Second))
	got := car.notices(now.Add(vehicleAlertGrace))
	if len(got) != 1 || got[0].kind != tirePressure || len(got[0].tires) != 2 {
		t.Fatalf("expected a grouped tire warning: %+v", got)
	}
	left, right := got[0].tires[0], got[0].tires[1]
	if left.wheel != "左前轮" || left.pressure == nil || *left.pressure != 2.25 || right.wheel != "右后轮" || right.pressure != nil {
		t.Fatalf("wrong tire warning readings: %+v, %+v", left, right)
	}
	now = now.Add(time.Minute)
	tracker.apply(1, "tpms_soft_warning_fl", "true", false, now)
	if got := car.notices(now.Add(vehicleAlertGrace)); len(got) != 0 {
		t.Fatalf("repeated warning: %+v", got)
	}
	tracker.apply(1, "tpms_soft_warning_fl", "false", false, now)
	tracker.apply(1, "tpms_soft_warning_fl", "true", false, now)
	if got := car.notices(now.Add(vehicleAlertGrace)); len(got) != 1 {
		t.Fatalf("new warning after recovery was suppressed: %+v", got)
	}
}

func TestGeofenceOnlyNotifiesForConfiguredNames(t *testing.T) {
	tracker := tracker{cars: make(map[int]*vehicle), geofences: map[string]bool{"家": true, "公司": true}}
	now := time.Unix(1_800_000_000, 0)
	for _, step := range []struct {
		value         string
		retained      bool
		left, arrived string
	}{
		{value: "家", retained: true},
		{value: "家"},
		{value: "公司", left: "家", arrived: "公司"},
		{value: "", left: "公司"},
		{value: "商场"},
		{value: "家", arrived: "家"},
	} {
		got := tracker.apply(1, "geofence", step.value, step.retained, now)
		if step.left == "" && step.arrived == "" {
			if len(got) != 0 {
				t.Errorf("%q emitted an unwanted event: %+v", step.value, got)
			}
		} else if len(got) != 1 || got[0].kind != geofenceChange || *got[0].fence != (geofenceAlert{step.left, step.arrived}) {
			t.Errorf("wrong transition for %q: %+v", step.value, got)
		}
	}
}
