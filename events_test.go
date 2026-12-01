package main

import (
	"slices"
	"testing"
	"time"
)

func TestTrackerTransitions(t *testing.T) {
	tracker := tracker{cars: make(map[int]*vehicle), threshold: 20}
	steps := []struct {
		carID    int
		field    string
		value    string
		retained bool
		want     []string
	}{
		{1, "state", "online", true, nil},
		{1, "state", "driving", false, []string{driveStart}},
		{1, "state", "offline", false, nil},
		{1, "state", "driving", false, nil},
		{2, "state", "charging", true, nil},
		{1, "state", "charging", false, []string{driveEnd, chargeStart}},
		{2, "state", "online", true, nil},
		{2, "state", "online", false, nil},
		{1, "state", "online", false, []string{chargeEnd}},
		{1, "battery_level", "19", true, nil},
		{1, "battery_level", "18", false, nil},
		{1, "battery_level", "21", false, nil},
		{1, "battery_level", "", false, nil},
		{1, "battery_level", "20", false, []string{lowBattery}},
		{1, "battery_level", "19", false, nil},
		{1, "update_available", "false", true, nil},
		{1, "update_available", "true", false, []string{updateAvailable}},
		{1, "update_available", "true", false, nil},
	}
	for _, step := range steps {
		var kinds []string
		for _, event := range tracker.apply(step.carID, step.field, step.value, step.retained, time.Now()) {
			kinds = append(kinds, event.kind)
		}
		if !slices.Equal(kinds, step.want) {
			t.Fatalf("car %d %s=%q (retained=%v) emitted %v, want %v", step.carID, step.field, step.value, step.retained, kinds, step.want)
		}
	}
}
