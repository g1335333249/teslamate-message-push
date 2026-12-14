package main

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestChargingProgressUsesMQTTWithoutDatabase(t *testing.T) {
	now := time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)
	tr := tracker{cars: make(map[int]*vehicle)}
	for field, value := range map[string]string{
		"state": "charging", "battery_level": "58", "charge_limit_soc": "80", "plugged_in": "true",
		"charging_state": "Charging", "charger_power": "7.2", "time_to_full_charge": "1.5",
	} {
		tr.apply(1, field, value, false, now)
	}
	car := tr.cars[1]
	queryAt := now.Add(20 * time.Minute)
	snapshot := func() ([]vehicleSnapshot, bool) {
		return []vehicleSnapshot{{id: 1, state: car.state, battery: car.battery, charge: car.charge}}, true
	}
	card := vehicleQueryCard(t.Context(), botCommand{name: "查充电", carID: 1}, config{}, nil, nil, snapshot, queryAt)
	data, err := json.Marshal(card)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"查充电", "充电中", "58%", "80%", "7.2 kW", "11:30", "1 小时 10 分"} {
		if !strings.Contains(string(data), want) {
			t.Errorf("missing %q in %s", want, data)
		}
	}
	tr.apply(1, "time_to_full_charge", "1.5", true, now)
	if !tr.cars[1].charge.finishEstimate.IsZero() {
		t.Fatal("retained samples must not restart the ETA countdown")
	}
}

func TestChargingPowerDropNeedsSustainedConfirmedLowPower(t *testing.T) {
	now := time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)
	tr := tracker{cars: make(map[int]*vehicle), trackPowerDrop: true}
	tr.apply(1, "state", "charging", true, now)
	tr.apply(1, "charging_state", "Charging", true, now)
	tr.apply(1, "charge_limit_soc", "80", true, now)
	tr.apply(1, "battery_level", "50", true, now)
	tr.apply(1, "charger_power", "20", true, now)
	for _, sample := range []struct {
		field, value string
		at           time.Duration
		want         bool
	}{
		{"charger_power", "5", time.Minute, false},
		{"charge_energy_added", "1", 5 * time.Minute, false},
		{"charger_power", "20", 6 * time.Minute, false},
		{"charger_power", "9", 8 * time.Minute, false},
		{"charge_energy_added", "2", 9 * time.Minute, false},
		{"charge_energy_added", "3", 11 * time.Minute, true},
		{"charge_energy_added", "4", 12 * time.Minute, false},
	} {
		got := tr.apply(1, sample.field, sample.value, false, now.Add(sample.at))
		if sample.want {
			if len(got) != 1 || got[0].kind != chargePowerDrop || got[0].powerDrop.referenceKW != 20 || got[0].powerDrop.currentKW != 9 {
				t.Fatalf("%+v: expected a 20 → 9 kW drop, got %+v", sample, got)
			}
		} else if len(got) > 0 {
			t.Fatalf("%+v: unexpected event %+v", sample, got)
		}
	}
}

func TestNavigationBatteryAlertsOncePerDestination(t *testing.T) {
	now := time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)
	tr := tracker{cars: make(map[int]*vehicle), arrivalThreshold: 10}
	for _, step := range []struct {
		field, value string
		retained     bool
		want         string
	}{
		{"state", "online", true, ""},
		{activeRouteTopic, `{"destination":"家","energy_at_arrival":7}`, true, ""},
		{"state", "driving", false, ""},
		{activeRouteTopic, `{"destination":"家","energy_at_arrival":12}`, false, ""},
		{activeRouteTopic, `{"destination":"家","energy_at_arrival":10,"miles_to_arrival":10}`, false, "家"},
		{activeRouteTopic, `{"destination":"家","energy_at_arrival":13}`, false, ""},
		{activeRouteTopic, `{"destination":"家","energy_at_arrival":6}`, false, ""},
		{activeRouteTopic, `{"destination":"公司","energy_at_arrival":8}`, false, "公司"},
		{activeRouteTopic, `{"error":"No active route available"}`, false, ""},
		{activeRouteTopic, `{"destination":"公司","energy_at_arrival":7}`, false, "公司"},
		{"state", "online", false, ""},
		{activeRouteTopic, `{"destination":"公司","energy_at_arrival":7}`, false, ""},
		{"state", "driving", false, ""},
		{"state", "online", false, ""},
		{activeRouteTopic, `{"destination":"商场","energy_at_arrival":7}`, false, ""},
		{"state", "driving", false, "商场"},
	} {
		got := tr.apply(1, step.field, step.value, step.retained, now)
		now = now.Add(time.Second)
		var sent []string
		for _, item := range got {
			if item.kind == navigationLowBattery {
				sent = append(sent, item.navigation.name)
			}
		}
		if strings.Join(sent, ",") != step.want {
			t.Fatalf("%+v: got navigation alerts %v", step, sent)
		}
	}
}
