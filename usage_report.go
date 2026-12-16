package main

import (
	"context"
	"database/sql"
	"log"
	"time"
	_ "time/tzdata"
)

type reportKind string

const (
	daily   reportKind = "daily"
	weekly  reportKind = "weekly"
	monthly reportKind = "monthly"
	yearly  reportKind = "yearly"
)

var reportKinds = []reportKind{daily, weekly, monthly, yearly}

type reportWindow struct {
	kind               reportKind
	start, end, sendAt time.Time
}

func midnight(t time.Time) time.Time {
	y, m, d := t.Date()
	return time.Date(y, m, d, 0, 0, 0, 0, t.Location())
}

func tenAM(t time.Time) time.Time {
	y, m, d := t.Date()
	return time.Date(y, m, d, 10, 0, 0, 0, t.Location())
}

func latestReport(kind reportKind, now time.Time) reportWindow {
	day := midnight(now)
	switch kind {
	case yearly:
		day = time.Date(now.Year(), 1, 1, 0, 0, 0, 0, now.Location())
		if now.Before(tenAM(day)) {
			day = day.AddDate(-1, 0, 0)
		}
		return reportWindow{kind, day.AddDate(-1, 0, 0), day, tenAM(day)}
	case weekly:
		daysSinceMonday := (int(day.Weekday()) + 6) % 7
		day = day.AddDate(0, 0, -daysSinceMonday)
		if now.Before(tenAM(day)) {
			day = day.AddDate(0, 0, -7)
		}
		return reportWindow{kind, day.AddDate(0, 0, -7), day, tenAM(day)}
	case monthly:
		day = day.AddDate(0, 0, 1-day.Day())
		if now.Before(tenAM(day)) {
			day = day.AddDate(0, -1, 0)
		}
		return reportWindow{kind, day.AddDate(0, -1, 0), day, tenAM(day)}
	default:
		if now.Before(tenAM(day)) {
			day = day.AddDate(0, 0, -1)
		}
		return reportWindow{kind, tenAM(day.AddDate(0, 0, -1)), tenAM(day), tenAM(day)}
	}
}

func (w reportWindow) title() string {
	switch w.kind {
	case yearly:
		return "年度用车总结"
	case weekly:
		return "每周用车总结"
	case monthly:
		return "每月用车总结"
	default:
		return "每日用车总结"
	}
}

func (w reportWindow) previous() reportWindow {
	return latestReport(w.kind, w.sendAt.Add(-time.Nanosecond))
}

// Wait a few seconds for MQTT events observed just before the window closed.
const reportGrace = 3 * time.Second

func runUsageReports(ctx context.Context, cfg config, store *usageStore, db *sql.DB, destination feishu, activated time.Time, health *healthMonitor) {
	for ctx.Err() == nil {
		cfg := cfg.current()
		now := time.Now().Add(-reportGrace).In(cfg.reportZone)
		for _, kind := range reportKinds {
			if !cfg.on(string(kind)) || db == nil && (kind != daily || !cfg.quiet.digestEnabled()) {
				continue
			}
			window := latestReport(kind, now)
			if window.sendAt.Before(activated) {
				continue
			}
			err := sendUsageReport(ctx, cfg, store, db, destination, window)
			health.observe(window.title()+"投递", err == nil, time.Now())
			if err != nil && ctx.Err() == nil {
				log.Printf("%s usage report for %s failed: %v", kind, window.end.Format(time.RFC3339), err)
			}
		}
		next := time.Now().Add(-reportGrace).Truncate(time.Minute).Add(time.Minute + reportGrace)
		timer := time.NewTimer(time.Until(next))
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
	}
}

func sendUsageReport(ctx context.Context, cfg config, store *usageStore, db *sql.DB, destination feishu, w reportWindow) error {
	deliveryWindow := w
	if db == nil {
		deliveryWindow.kind = "quiet_daily"
	}
	sent, err := store.reportSent(deliveryWindow)
	if err != nil || sent {
		return err
	}
	var quiet map[quietCount]int
	if w.kind == daily {
		quiet, err = store.quietTotals(w, cfg.carIDs)
		if err != nil {
			return err
		}
	}
	if db == nil {
		if len(quiet) > 0 {
			card := newTeslaMateCard("每日消息摘要", "blue")
			card.Elements = append(card.Elements, cardNote(w.start.Format("2006-01-02 15:04")+" → "+w.end.Format("2006-01-02 15:04")))
			appendQuietDigest(&card, quiet, nil)
			if err := destination.sendCard(ctx, card); err != nil {
				return err
			}
		}
		return store.markReportSent(deliveryWindow)
	}
	card, rows, err := buildUsageReport(ctx, cfg, store, db, w)
	if err != nil {
		return err
	}
	appendQuietDigest(&card, quiet, rows)
	appendPoster(ctx, &card, destination.images, db, cfg, w, rows)
	if err := destination.sendCard(ctx, card); err != nil {
		return err
	}
	return store.markReportSent(deliveryWindow)
}

func commandWindow(name string, now time.Time) reportWindow {
	day := midnight(now)
	w := reportWindow{kind: daily, start: day, end: now}
	switch name {
	case "昨日总结":
		w.start, w.end = day.AddDate(0, 0, -1), day
	case "本周总结":
		w.kind = weekly
		w.start = day.AddDate(0, 0, -((int(day.Weekday()) + 6) % 7))
	case "本月总结":
		w.kind = monthly
		w.start = day.AddDate(0, 0, 1-day.Day())
	case "年度总结":
		w.kind = yearly
		w.start = time.Date(day.Year(), 1, 1, 0, 0, 0, 0, day.Location())
	}
	return w
}

func buildUsageReport(ctx context.Context, cfg config, store *usageStore, db *sql.DB, w reportWindow) (feishuCard, []vehicleUsage, error) {
	queryCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	rows, err := readVehicleUsage(queryCtx, db, w, cfg.carIDs)
	if err != nil {
		return feishuCard{}, nil, err
	}
	var sentry, standby map[int]parkingDrainTotal
	if store != nil {
		sentry, err = store.parkingDrainTotals(w.start, w.end, cfg.carIDs, sentryBucket)
		if err != nil {
			return feishuCard{}, nil, err
		}
		standby, err = store.parkingDrainTotals(w.start, w.end, cfg.carIDs, standbyBucket)
		if err != nil {
			return feishuCard{}, nil, err
		}
	}
	for i := range rows {
		rows[i].sentryDrain = sentry[rows[i].id]
		rows[i].standbyDrain = standby[rows[i].id]
	}
	if w.kind != daily {
		groups, err := readChargeBreakdown(queryCtx, db, w, cfg.carIDs, cfg.homeChargingIDs)
		if err != nil {
			return feishuCard{}, nil, err
		}
		for i := range rows {
			rows[i].chargingKinds = groups[rows[i].id]
		}
	}
	estimates, estimateErr := estimatedHomeCosts(queryCtx, db, cfg, w)
	if estimateErr != nil {
		log.Printf("home tariff: %v", estimateErr)
	} else {
		for i := range rows {
			rows[i].homeEstimate = estimates[rows[i].id]
		}
	}
	var comparison *usageComparison
	if w.kind != daily && !w.sendAt.IsZero() {
		previous := w.previous()
		previousRows, err := readVehicleUsage(queryCtx, db, previous, cfg.carIDs)
		if err != nil {
			return feishuCard{}, nil, err
		}
		var previousPoints map[int]int
		if store != nil {
			previousPoints, err = store.sentryTotals(previous.start, previous.end, cfg.carIDs)
			if err != nil {
				return feishuCard{}, nil, err
			}
		}
		comparison = newUsageComparison(previousRows, previousPoints)
	}
	batteryCtx, stopBattery := context.WithTimeout(ctx, 8*time.Second)
	batteries, err := readBatteryTrends(batteryCtx, db, w, cfg)
	stopBattery()
	if err != nil {
		if ctx.Err() == nil {
			log.Printf("read battery metrics for %s report: %v", w.kind, err)
		}
	} else {
		for i := range rows {
			if battery, ok := batteries[rows[i].id]; ok {
				rows[i].battery = &battery
			}
		}
	}
	sampleTimeout := 15 * time.Second
	if w.kind == yearly {
		sampleTimeout = 45 * time.Second
	}
	sampleCtx, stopSamples := context.WithTimeout(ctx, sampleTimeout)
	samples, sampleErr := readSamples(sampleCtx, db, w, cfg.carIDs, true, w.kind != daily && !cfg.on("privacy"))
	stopSamples()
	if sampleErr != nil {
		log.Printf("report drive details: %v", sampleErr)
	}
	for i, row := range rows {
		if sampleErr == nil {
			rows[i].insights = driveInsights(samples[row.id], w, row, cfg.rangeBands)
		} else if row.drives > 0 {
			rows[i].insights = []cardElement{cardNote("本期轨迹分析暂不可用。")}
		}
		if cfg.on("flows") {
			if text := appendFlow(cfg, row); text != "" {
				rows[i].insights = append(rows[i].insights, cardNote(text))
			}
		}
		if text := cfg.prices.estimate(row); text != "" {
			rows[i].insights = append(rows[i].insights, cardNote(text))
		}
	}
	card := formatUsageReport(w, rows, parkingDrainPoints(sentry), cfg.sentryCapacity, comparison)
	return card, rows, nil
}
