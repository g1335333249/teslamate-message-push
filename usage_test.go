package main

import (
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestReportWindows(t *testing.T) {
	zone, err := time.LoadLocation("Asia/Shanghai")
	if err != nil {
		t.Fatal(err)
	}
	mondayFirst := time.Date(2026, 6, 1, 10, 0, 0, 0, zone)
	for _, tc := range []struct {
		kind       reportKind
		start, end string
	}{
		{daily, "2026-05-31 10:00", "2026-06-01 10:00"},
		{weekly, "2026-05-25 00:00", "2026-06-01 00:00"},
		{monthly, "2026-05-01 00:00", "2026-06-01 00:00"},
	} {
		w := latestReport(tc.kind, mondayFirst)
		const layout = "2006-01-02 15:04"
		if !w.sendAt.Equal(mondayFirst) || w.start.Format(layout) != tc.start || w.end.Format(layout) != tc.end {
			t.Fatalf("%s got %+v", tc.kind, w)
		}
		previous := latestReport(tc.kind, mondayFirst.Add(-time.Second))
		if !previous.sendAt.Before(w.sendAt) {
			t.Fatalf("%s was picked before 10:00", tc.kind)
		}
	}
	ny, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatal(err)
	}
	dst := latestReport(daily, time.Date(2026, 3, 8, 10, 0, 0, 0, ny))
	if dst.end.Sub(dst.start) != 23*time.Hour || dst.start.Hour() != 10 || dst.end.Hour() != 10 {
		t.Fatalf("report must follow the local calendar across DST: %+v", dst)
	}
}

func TestSentryDropOnlyWhileParked(t *testing.T) {
	store, err := openUsageStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.db.Close()
	start := time.Date(2026, 6, 1, 9, 0, 0, 0, time.UTC)
	watch := &sentryWatch{}
	step := func(offset time.Duration, field, value string, retained bool) {
		watch.apply(field, value, retained, start.Add(offset))
	}
	commit := func(offset time.Duration) *sentryAlert {
		alert, err := watch.commit(start.Add(offset), store, 1, 2)
		if err != nil {
			t.Fatal(err)
		}
		return alert
	}
	step(0, "state", "online", true)
	step(0, "battery_level", "80", true)
	step(0, "sentry_mode", "true", true)
	step(time.Minute, "battery_level", "79", false)
	if got := commit(time.Minute + sentryGrace); got != nil {
		t.Fatalf("one point must not notify: %+v", got)
	}
	step(2*time.Minute, "battery_level", "78", false)
	if got := commit(2*time.Minute + sentryGrace); got == nil || got.from != 80 || got.to != 78 {
		t.Fatalf("expected a 2 point alarm, got %+v", got)
	}
	step(3*time.Minute, "battery_level", "79", false)
	step(4*time.Minute, "battery_level", "78", false)
	if got := commit(4*time.Minute + sentryGrace); got != nil {
		t.Fatal("rebound generated a second alert")
	}
	step(5*time.Minute, "battery_level", "76", false)
	step(5*time.Minute+time.Second, "state", "driving", false)
	if got := commit(5*time.Minute + sentryGrace); got != nil {
		t.Fatal("driving transition was counted")
	}
	step(6*time.Minute, "battery_level", "68", false)
	step(7*time.Minute, "state", "charging", false)
	step(8*time.Minute, "battery_level", "65", false)
	if got := commit(8*time.Minute + sentryGrace); got != nil {
		t.Fatal("charging drop was counted")
	}
	totals, err := store.sentryTotals(start, start.Add(2*time.Minute), nil)
	if err != nil || totals[1] != 1 {
		t.Fatalf("window end must exclude exactly equal timestamp: %v, %v", totals, err)
	}
	totals, err = store.sentryTotals(start.Add(2*time.Minute), start.Add(9*time.Minute), nil)
	if err != nil || totals[1] != 1 {
		t.Fatalf("window start must include exactly equal timestamp: %v, %v", totals, err)
	}
}

func TestUsageStorePersistsDeliveryAndSentry(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "data")
	store, err := openUsageStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 7, 1, 10, 0, 0, 0, time.UTC)
	w := latestReport(monthly, now)
	if _, err := store.activateReports("UTC", midnight(now)); err != nil {
		t.Fatal(err)
	}
	if err := store.recordSentry(w.start, 7, 2); err != nil {
		t.Fatal(err)
	}
	if err := store.recordSentry(w.end, 7, 3); err != nil {
		t.Fatal(err)
	}
	if err := store.markReportSent(w); err != nil {
		t.Fatal(err)
	}
	if err := store.db.Close(); err != nil {
		t.Fatal(err)
	}

	store, err = openUsageStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer store.db.Close()
	activation, err := store.activateReports("UTC", midnight(now.AddDate(0, 0, 1)))
	if err != nil || !activation.Equal(midnight(now)) {
		t.Fatalf("activation lost after reopen: %v, %v", activation, err)
	}
	sent, err := store.reportSent(w)
	if err != nil || !sent {
		t.Fatalf("delivery marker lost after reopen: %v, %v", sent, err)
	}
	dailySent, err := store.reportSent(latestReport(daily, now))
	if err != nil || dailySent {
		t.Fatalf("another cadence was marked sent: %v, %v", dailySent, err)
	}
	totals, err := store.sentryTotals(w.start, w.end, map[int]bool{7: true})
	if err != nil || totals[7] != 2 {
		t.Fatalf("sentry loss lost after reopen: %v, %v", totals, err)
	}
}

func TestUsageCardReportsMissingAndEstimatedEnergy(t *testing.T) {
	w := latestReport(daily, time.Date(2026, 7, 1, 10, 0, 0, 0, time.UTC))
	msg := formatUsageReport(w, []vehicleUsage{
		{id: 1, name: "测试车", drives: 2, distanceDrives: 2, energyDrives: 1, distanceKM: 12, drivingSeconds: 2400, drivingKWh: 1.5, energyDistanceKM: 10, energyWithDistanceKWh: 1.5, charges: 1, energyCharges: 1, chargedKWh: 5},
		{id: 2, drives: 1},
	}, map[int]int{1: 2}, map[int]float64{1: 60})
	wantRows := []struct {
		index       int
		left, right []string
	}{
		{2, []string{"行驶里程", "**12.00 km**", "2 段行程 · 40 分钟"}, []string{"行驶净耗电", "1.50 kWh", "平均 150 Wh/km", "覆盖 1/2 段"}},
		{3, []string{"充入电量", "**5.00 kWh**"}, []string{"哨兵停车掉电", "**2 个百分点**", "约 1.20 kWh"}},
		{6, []string{"行驶里程", "**暂无数据**"}, []string{"行驶净耗电", "**暂无数据**"}},
	}
	for _, want := range wantRows {
		row := msg.Card.Elements[want.index]
		if row.Tag != "column_set" || row.FlexMode != "bisect" || len(row.Columns) != 2 {
			t.Fatalf("report item %d is not a two-column metric row: %+v", want.index, row)
		}
		for i, labels := range [][]string{want.left, want.right} {
			content := row.Columns[i].Elements[0].Content
			for _, label := range labels {
				if !strings.Contains(content, label) {
					t.Errorf("card missing %q: %s", label, content)
				}
			}
		}
	}
}

func TestUsageCardEmptyDayAndPeriodColors(t *testing.T) {
	zone, err := time.LoadLocation("Asia/Shanghai")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 1, 10, 0, 0, 0, zone)
	for _, sample := range []struct {
		kind    reportKind
		palette string
	}{{daily, "blue"}, {weekly, "turquoise"}, {monthly, "purple"}} {
		window := latestReport(sample.kind, now)
		msg := formatUsageReport(window, []vehicleUsage{{id: 1}}, nil, nil)
		if msg.Type != "interactive" || msg.Card.Header.Template != sample.palette || len(msg.Card.Elements) != 3 {
			t.Fatalf("unexpected empty report layout: %+v", msg.Card)
		}
		period := msg.Card.Elements[0].Notes[0].Content
		if !strings.Contains(period, "北京时间") || !strings.Contains(period, window.start.Format("2006-01-02 15:04")) {
			t.Errorf("unexpected report period: %s", period)
		}
		if msg.Card.Elements[2].Text.Content != "本期暂无行驶、充电或哨兵掉电记录。" {
			t.Error("empty report should summarize the lack of activity")
		}
	}
}
