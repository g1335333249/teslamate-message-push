package main

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"
)

type quietHours struct {
	start, end int
	enabled    bool
}

type quietPolicy struct {
	hours quietHours
	cars  map[int]quietHours
	mode  string
}

func loadQuietPolicy(values map[string]string) (quietPolicy, error) {
	hours, err := parseQuietHours(strings.TrimSpace(values["QUIET_HOURS"]))
	if err != nil {
		return quietPolicy{}, fmt.Errorf("QUIET_HOURS: %w", err)
	}
	quiet := quietPolicy{hours: hours, mode: strings.TrimSpace(values["QUIET_MODE"])}
	switch quiet.mode {
	case "":
		quiet.mode = "digest"
	case "mute", "digest":
	default:
		return quietPolicy{}, fmt.Errorf("QUIET_MODE must be digest or mute")
	}
	if raw := strings.TrimSpace(values["QUIET_HOURS_BY_CAR"]); raw != "" {
		quiet.cars = make(map[int]quietHours)
		for entry := range strings.SplitSeq(raw, ",") {
			id, span, ok := strings.Cut(entry, "=")
			carID, err := strconv.Atoi(strings.TrimSpace(id))
			if !ok || err != nil || carID <= 0 || strings.TrimSpace(span) == "" {
				return quietPolicy{}, fmt.Errorf("QUIET_HOURS_BY_CAR must contain car ID and hours, such as 1=23:00-07:00,2=off")
			}
			hours, err := parseQuietHours(strings.TrimSpace(span))
			if err != nil {
				return quietPolicy{}, fmt.Errorf("QUIET_HOURS_BY_CAR: %w", err)
			}
			quiet.cars[carID] = hours
		}
	}
	return quiet, nil
}

func parseQuietHours(raw string) (quietHours, error) {
	if raw == "" || raw == "off" {
		return quietHours{}, nil
	}
	start, end, _ := strings.Cut(raw, "-")
	from, startErr := time.Parse("15:04", start)
	to, endErr := time.Parse("15:04", end)
	if startErr != nil || endErr != nil || from.Equal(to) {
		return quietHours{}, fmt.Errorf("use different HH:MM-HH:MM times or off")
	}
	return quietHours{start: from.Hour()*60 + from.Minute(), end: to.Hour()*60 + to.Minute(), enabled: true}, nil
}

func (q quietPolicy) action(kind string, carID int, t time.Time) string {
	switch kind {
	case loggerHealth, parkingSafety, tirePressure, chargeInterrupted, lowBattery, navigationLowBattery, sentryEnergy, standbyDrain:
		return ""
	}
	hours, overridden := q.cars[carID]
	if !overridden {
		hours = q.hours
	}
	if !hours.enabled {
		return ""
	}
	minute := t.Hour()*60 + t.Minute()
	if (hours.start < hours.end && minute >= hours.start && minute < hours.end) ||
		(hours.start > hours.end && (minute >= hours.start || minute < hours.end)) {
		return q.mode
	}
	return ""
}

func (q quietPolicy) digestEnabled() bool {
	if q.mode != "digest" {
		return false
	}
	if q.hours.enabled {
		return true
	}
	for _, hours := range q.cars {
		if hours.enabled {
			return true
		}
	}
	return false
}

type quietCount struct {
	carID int
	kind  string
}

func appendQuietDigest(card *feishuCard, counts map[quietCount]int, rows []vehicleUsage) {
	if len(counts) == 0 {
		return
	}
	names := make(map[int]string, len(rows))
	for _, row := range rows {
		names[row.id] = strings.Join(strings.Fields(row.name), " ")
	}
	keys := make([]quietCount, 0, len(counts))
	for key := range counts {
		keys = append(keys, key)
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].carID != keys[j].carID {
			return keys[i].carID < keys[j].carID
		}
		return keys[i].kind < keys[j].kind
	})
	card.Elements = append(card.Elements, cardElement{Tag: "hr"}, cardElement{Tag: "markdown", Content: "**免打扰时段汇总**"})
	var parts []string
	carID := keys[0].carID
	appendCar := func() {
		name := names[carID]
		if name == "" {
			name = fmt.Sprintf("车辆 #%d", carID)
		}
		card.Elements = append(card.Elements, cardElement{Tag: "div", Text: plain(name + " · " + strings.Join(parts, " · "))})
	}
	for _, key := range keys {
		if key.carID != carID {
			appendCar()
			parts, carID = parts[:0], key.carID
		}
		parts = append(parts, fmt.Sprintf("%s × %d", labelFor(key.kind), counts[key]))
	}
	appendCar()
}
