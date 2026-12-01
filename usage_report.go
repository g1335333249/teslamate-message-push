package main

import (
	"context"
	"database/sql"
	"fmt"
	"log"
	"strings"
	"time"
	_ "time/tzdata"
)

type reportKind string

const (
	daily   reportKind = "daily"
	weekly  reportKind = "weekly"
	monthly reportKind = "monthly"
)

var reportKinds = []reportKind{daily, weekly, monthly}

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
	case weekly:
		return "每周用车总结"
	case monthly:
		return "每月用车总结"
	default:
		return "每日用车总结"
	}
}

// Wait a few seconds for MQTT events observed just before the window closed.
const reportGrace = 3 * time.Second

func runUsageReports(ctx context.Context, cfg config, store *usageStore, db *sql.DB, destination feishu, activated time.Time) {
	for ctx.Err() == nil {
		now := time.Now().Add(-reportGrace).In(cfg.reportZone)
		for _, kind := range reportKinds {
			window := latestReport(kind, now)
			if window.sendAt.Before(activated) {
				continue
			}
			if err := sendUsageReport(ctx, cfg, store, db, destination, window); err != nil && ctx.Err() == nil {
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
	sent, err := store.reportSent(w)
	if err != nil || sent {
		return err
	}
	queryCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	rows, err := readVehicleUsage(queryCtx, db, w, cfg.carIDs)
	if err != nil {
		return err
	}
	points, err := store.sentryTotals(w.start, w.end, cfg.carIDs)
	if err != nil {
		return err
	}
	message := formatUsageReport(w, rows, points, cfg.sentryCapacity)
	if err := destination.sendMessage(ctx, message); err != nil {
		return err
	}
	return store.markReportSent(w)
}

func formatUsageReport(w reportWindow, rows []vehicleUsage, sentry map[int]int, capacity map[int]float64) feishuMessage {
	const layout = "2006-01-02 15:04"
	card := &feishuCard{Header: cardHeader{Title: *plain("TeslaMate · " + w.title()), Template: "blue"}}
	addText := func(txt string) {
		card.Elements = append(card.Elements, cardElement{Tag: "div", Text: plain(txt)})
	}
	addText(fmt.Sprintf("%s 至 %s\n时区 %s", w.start.Format(layout), w.end.Format(layout), w.end.Location()))
	if len(rows) == 0 {
		addText("未找到所选车辆的用车记录。")
	}
	for _, row := range rows {
		name := strings.Join(strings.Fields(row.name), " ")
		if name == "" {
			name = fmt.Sprintf("车辆 #%d", row.id)
		}
		minutes := int(row.drivingSeconds/60 + 0.5)
		distance := fmt.Sprintf("行驶 %.2f km", row.distanceKM)
		if row.distanceDrives < row.drives {
			if row.distanceDrives == 0 {
				distance = "行驶里程暂无数据"
			} else {
				distance += fmt.Sprintf("（覆盖 %d/%d 段）", row.distanceDrives, row.drives)
			}
		}
		text := fmt.Sprintf("%s\n%s · %d 小时 %d 分钟 · %d 段行程", name, distance, minutes/60, minutes%60, row.drives)
		switch {
		case row.energyDrives > 0:
			text += fmt.Sprintf("\n行驶净耗电约 %.2f kWh", row.drivingKWh)
			if row.energyDistanceKM > 0 {
				text += fmt.Sprintf(" · %.0f Wh/km", row.energyWithDistanceKWh*1000/row.energyDistanceKM)
			}
			if row.energyDrives < row.drives {
				text += fmt.Sprintf("（覆盖 %d/%d 段）", row.energyDrives, row.drives)
			}
		case row.drives > 0:
			text += "\n行驶净耗电暂无数据"
		}
		switch {
		case row.energyCharges > 0:
			text += fmt.Sprintf("\n充入 %.2f kWh · %d 次充电", row.chargedKWh, row.charges)
			if row.energyCharges < row.charges {
				text += fmt.Sprintf("（电量覆盖 %d/%d 次）", row.energyCharges, row.charges)
			}
		case row.charges > 0:
			text += fmt.Sprintf("\n%d 次充电 · 充入电量暂无数据", row.charges)
		}
		if points := sentry[row.id]; points > 0 {
			text += fmt.Sprintf("\n哨兵开启期间记录到停车掉电 %d 个百分点", points)
			if kwh := capacity[row.id] * float64(points) / 100; kwh > 0 {
				text += fmt.Sprintf("（约 %.2f kWh）", kwh)
			}
		} else {
			text += "\n暂无哨兵开启期间的停车掉电记录"
		}
		addText(text)
	}
	addText("跨统计边界的行程与充电按重叠时长分摊。哨兵开启期间的掉电可能包含其他停车用电。")
	return feishuMessage{Type: "interactive", Card: card}
}
