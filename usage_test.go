package main

import (
	"database/sql"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestBatteryUsageShownInEveryReportPeriod(t *testing.T) {
	now := time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC)
	for _, kind := range []reportKind{daily, weekly, monthly} {
		w := latestReport(kind, now)
		row := vehicleUsage{id: 1, battery: &batteryUsage{
			first: sql.Null[int]{V: 80, Valid: true}, last: sql.Null[int]{V: 70, Valid: true},
			firstAt: sql.NullTime{Time: w.start.Add(time.Minute), Valid: true},
			lastAt:  sql.NullTime{Time: w.end.Add(-time.Minute), Valid: true},
			min:     sql.Null[int]{V: 47, Valid: true}, max: sql.Null[int]{V: 80, Valid: true},
			usable: sql.Null[int]{V: 66, Valid: true}, lastRange: sql.NullFloat64{Float64: 335.3, Valid: true},
			capacity: sql.NullFloat64{Float64: 59.9, Valid: true}, capacitySamples: 3,
		}}
		body, err := json.Marshal(formatUsageReport(w, []vehicleUsage{row, {id: 2, battery: &batteryUsage{capacitySamples: 1}}}, nil, nil, nil))
		if err != nil {
			t.Fatal(err)
		}
		for _, want := range []string{"80% → 70%", "47%–80%", "可用电量 66%", "335.3 km", "59.9 kWh", "3 次有效充电", "本期暂无电池采样", "1 次有效充电"} {
			if !strings.Contains(string(body), want) {
				t.Errorf("%s: missing %q in %s", kind, want, body)
			}
		}
	}
}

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
		if got := w.previous(); got != previous || !got.end.Equal(w.start) {
			t.Fatalf("%s comparison is not the immediately preceding period: %+v", tc.kind, got)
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

func TestUsageComparisonAndCostCoverage(t *testing.T) {
	current := vehicleUsage{id: 1, drives: 3, distanceDrives: 3, energyDrives: 3,
		distanceKM: 100, energyDistanceKM: 100, energyWithDistanceKWh: 16,
		charges: 2, costCharges: 1, chargeCost: 14.5}
	previous := vehicleUsage{id: 1, drives: 2, distanceDrives: 2, energyDrives: 2,
		distanceKM: 80, energyDistanceKM: 80, energyWithDistanceKWh: 14.4}
	w := latestReport(weekly, time.Date(2026, 6, 8, 10, 0, 0, 0, time.UTC))
	card := formatUsageReport(w, []vehicleUsage{current}, map[int]int{1: 2}, nil,
		newUsageComparison([]vehicleUsage{previous}, map[int]int{1: 4}))
	if changes := card.Elements[5].Content; changes != "**较上周**\n行驶里程 +20.00 km\n平均能耗 -20 Wh/km\n哨兵停车掉电 -2%" {
		t.Fatalf("wrong week-over-week figures: %s", changes)
	}
	columns := card.Elements[4].Columns
	if !strings.Contains(columns[0].Elements[0].Content, "费用覆盖 1/2 次充电") || !strings.Contains(columns[1].Elements[0].Content, "暂无完整数据") {
		t.Fatalf("partial costs were not labeled: %+v", columns)
	}
	current.costCharges = 2
	if got := usageCostMetrics(current).Columns[1].Elements[0].Content; !strings.Contains(got, "14.50 / 100 km") {
		t.Fatalf("wrong cost per 100 km: %s", got)
	}
	current.distanceDrives = 2
	if got := usageChanges(monthly, current, previous, 2, 0); got != "**较上月**\n哨兵停车掉电上期暂无记录" {
		t.Fatalf("missing history was displayed as zero: %s", got)
	}
	if got := usageChanges(monthly, current, previous, 0, 4); got != "**较上月**\n哨兵停车掉电本期暂无记录，上期 4%" {
		t.Fatalf("wrong display for previous parking drain: %s", got)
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
	step(0, ratedRangeTopic, "420.5", true)
	step(time.Minute, "battery_level", "79", false)
	step(time.Minute+time.Second, ratedRangeTopic, "415.5", false)
	if got := commit(time.Minute + sentryGrace); got != nil {
		t.Fatalf("one point must not notify: %+v", got)
	}
	step(2*time.Minute, "battery_level", "78", false)
	step(2*time.Minute+time.Second, ratedRangeTopic, "410.5", false)
	if got := commit(2*time.Minute + sentryGrace); got == nil || got.from != 80 || got.to != 78 ||
		got.fromRangeKM == nil || *got.fromRangeKM != 420.5 || got.toRangeKM == nil || *got.toRangeKM != 410.5 {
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
	if err := store.recordParkingDrain(w.start, 7, 2, false, nil); err != nil {
		t.Fatal(err)
	}
	delta := -10.5
	if err := store.recordParkingDrain(w.start.Add(time.Hour), 7, 3, false, &delta); err != nil {
		t.Fatal(err)
	}
	if err := store.recordParkingDrain(w.end, 7, 3, false, nil); err != nil {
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
	totals, err := store.parkingDrainTotals(w.start, w.end, map[int]bool{7: true}, sentryBucket)
	if err != nil || totals[7] != (parkingDrainTotal{points: 5, rangePoints: 3, rangeKM: -10.5}) {
		t.Fatalf("sentry loss lost after reopen: %v, %v", totals, err)
	}
	if detail := parkingRangeDetail(totals[7]); detail != "表显续航减少 10.5 km（覆盖掉电 3%，累计掉电 5%）" {
		t.Fatalf("report should show partial range coverage: %s", detail)
	}
}

func TestUsageCardReportsMissingAndEstimatedEnergy(t *testing.T) {
	w := latestReport(daily, time.Date(2026, 7, 1, 10, 0, 0, 0, time.UTC))
	card := formatUsageReport(w, []vehicleUsage{
		{id: 1, name: "测试车", drives: 2, distanceDrives: 2, energyDrives: 1, distanceKM: 12, drivingSeconds: 2400, drivingKWh: 1.5, energyDistanceKM: 10, energyWithDistanceKWh: 1.5, charges: 1, energyCharges: 1, chargedKWh: 5},
		{id: 2, drives: 1, standbyDrain: parkingDrainTotal{points: 4}},
	}, map[int]int{1: 2}, map[int]float64{1: 60}, nil)
	wantRows := []struct {
		index       int
		left, right []string
	}{
		{2, []string{"行驶里程", "**12.00 km**", "2 段行程 · 40 分钟"}, []string{"行驶净耗电", "1.50 kWh", "平均 150 Wh/km", "覆盖 1/2 段"}},
		{3, []string{"充入电量", "**5.00 kWh**"}, []string{"哨兵停车掉电", "**2%**", "约 1.20 kWh"}},
		{6, []string{"行驶里程", "**暂无数据**"}, []string{"行驶净耗电", "**暂无数据**"}},
	}
	for _, want := range wantRows {
		row := card.Elements[want.index]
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
	if got := card.Elements[7].Content; got != "哨兵关闭停车掉电　**4%**" {
		t.Fatalf("wrong standby drain display: %s", got)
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
		card := formatUsageReport(window, []vehicleUsage{{id: 1}}, nil, nil, nil)
		if card.Header.Template != sample.palette || len(card.Elements) != 3 {
			t.Fatalf("unexpected empty report layout: %+v", card)
		}
		period := card.Elements[0].Notes[0].Content
		if !strings.Contains(period, "北京时间") || !strings.Contains(period, window.start.Format("2006-01-02 15:04")) {
			t.Errorf("unexpected report period: %s", period)
		}
		if card.Elements[2].Text.Content != "本期暂无行驶、充电或停车掉电记录。" {
			t.Error("empty report should summarize the lack of activity")
		}
	}
}
