package main

import (
	"database/sql"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func requireCardText(t *testing.T, card any, want ...string) string {
	t.Helper()
	b, err := json.Marshal(card)
	if err != nil {
		t.Fatal(err)
	}
	text := string(b)
	for _, s := range want {
		if !strings.Contains(text, s) {
			t.Fatalf("missing %q in %s", s, text)
		}
	}
	return text
}

func TestCommandWindowsAndAnnualSchedule(t *testing.T) {
	zone, _ := time.LoadLocation("Asia/Shanghai")
	now := time.Date(2026, 12, 16, 13, 15, 0, 0, zone)
	for cmd, day := range map[string]string{"今日总结": "12-16", "昨日总结": "12-15", "本周总结": "12-14", "本月总结": "12-01", "年度总结": "01-01"} {
		w := commandWindow(cmd, now)
		end := now
		if cmd == "昨日总结" {
			end = midnight(now)
		}
		if w.start.Format("01-02 15:04") != day+" 00:00" || !w.end.Equal(end) || !w.sendAt.IsZero() {
			t.Fatal(cmd, w)
		}
	}
	first := time.Date(2027, 1, 1, 10, 0, 0, 0, zone)
	w := latestReport(yearly, first)
	if w.start.Year() != 2026 || w.end.Year() != 2027 || w.end.Hour() != 0 || !w.sendAt.Equal(first) || !w.previous().end.Equal(w.start) {
		t.Fatal(w)
	}
}

func TestDriveInsightsUseMatchedTotals(t *testing.T) {
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	row := vehicleUsage{drives: 3, energyDrives: 3, distanceDrives: 3, drivingKWh: 16, distanceKM: 100}
	w := reportWindow{kind: yearly, start: start, end: start.AddDate(1, 0, 0)}
	var samples []driveSample
	for i, pair := range [][2]float64{{8, 10}, {15, 30}, {0, 0}} {
		at := start.Add(time.Duration(i) * time.Hour)
		samples = append(samples, driveSample{historicalDrive: historicalDrive{start: at, end: at.Add(time.Minute), origin: "家", destination: "公司", distance: sql.NullFloat64{Float64: float64(i + 1), Valid: true}}, gps: pair[0], drop: pair[1]})
	}
	requireCardText(t, driveInsights(samples, w, row, rangeThresholds{}), "57.50%", "覆盖 2/3 段", "按月趋势", "常走路线", "最长行程", "最常到达")
	var partial driveTotals
	partial.add(samples[0], start.Add(30*time.Second), w.end)
	if partial.gps != 4 || partial.drop != 5 {
		t.Fatal(partial)
	}
	prices := costSettings{electric: 0.5, fuel: 8, liters: 7}
	requireCardText(t, prices.estimate(row), "8.00", "0.080/km", "+48.00")
	row.energyDrives--
	if prices.estimate(row) != "" {
		t.Fatal("incomplete usage was priced")
	}
}

func TestRangeThresholdsAndShortDrives(t *testing.T) {
	for _, value := range []string{"80,50,70,90", "70,80", "70,80,90,100,110"} {
		if _, err := parseRangeThresholds(value); err == nil {
			t.Fatal(value)
		}
	}
	bands, err := parseRangeThresholds("50,60,70,80")
	if err != nil || !strings.Contains(bands.format(80), "优") {
		t.Fatal(err)
	}
	from, to := 400., 399.96
	_, detail := ratedRangeChange(&from, &to)
	if !strings.Contains(detail, "0.04") {
		t.Fatal(detail)
	}
	requireCardText(t, rangeAchievementMetric(&from, &to, .2, true, bands), "不足 0.1")
	to = 399.9
	requireCardText(t, rangeAchievementMetric(&from, &to, .08, true, bands), "80.00%")
	now := time.Now()
	r := tripMap{started: now, ended: now.Add(time.Hour), first: &gpsFix{at: now.Add(20 * time.Second)}, last: &gpsFix{at: now.Add(time.Hour)}, legs: make([]tripLeg, 200)}
	if !r.hasCompleteGPS() {
		t.Fatal("valid sparsely sampled route rejected")
	}
	r.first.at = now.Add(31 * time.Second)
	if r.hasCompleteGPS() {
		t.Fatal("missing endpoint accepted")
	}
}

func TestBatteryEstimatesAndConfiguration(t *testing.T) {
	values := map[string]string{"BATTERY_NEW_KWH": "1:60", "ELECTRICITY_PRICE_PER_KWH": "0.61"}
	cfg, err := configWith(values)
	if err != nil || cfg.prices.electric != .61 {
		t.Fatal(err)
	}
	b := batteryUsage{baseline: cfg.newCapacity[1], baselineSource: "手动配置", capacity: sql.NullFloat64{Float64: 57, Valid: true}, full: sql.NullFloat64{Float64: 380, Valid: true}, previousFull: sql.NullFloat64{Float64: 390, Valid: true}, capacitySamples: 4}
	var card feishuCard
	appendBatteryUsage(&card, reportWindow{}, b)
	requireCardText(t, card, "5.00%", "380.0 km", "-10.0 km")
	values["FUEL_PRICE_PER_L"] = "NaN"
	if _, err = configWith(values); err == nil {
		t.Fatal("accepted NaN")
	}
}

func TestCapacitySourcesAreExplicit(t *testing.T) {
	for _, tc := range []struct {
		source     string
		baseline   float64
		count      int
		want, omit string
	}{
		{"TeslaMate 设置", 60, 0, "估算衰减 5.00%", "早期观测基准"},
		{"", 60, 5, "容量变化 -5.00%", "新车"},
		{"", 57, 3, "容量变化 持平", "估算衰减"},
		{"", 0, 0, "暂不计算变化率", "估算衰减"},
	} {
		var card feishuCard
		b := batteryUsage{baseline: tc.baseline, earlySamples: tc.count, baselineSource: tc.source, capacity: sql.NullFloat64{Float64: 57, Valid: true}, capacitySamples: 5}
		appendBatteryUsage(&card, reportWindow{}, b)
		text := requireCardText(t, card, tc.want, tc.source)
		if strings.Contains(text, tc.omit) {
			t.Fatal(text)
		}
	}
	var card feishuCard
	appendBatteryUsage(&card, reportWindow{}, batteryUsage{baseline: 62, baselineSource: "TeslaMate 设置"})
	requireCardText(t, card, "新车基准 62.0 kWh", "TeslaMate 设置", "可用容量暂无估算")
}
