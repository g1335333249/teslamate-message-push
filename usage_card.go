package main

import (
	"fmt"
	"strings"
	"time"
)

func formatUsageReport(w reportWindow, rows []vehicleUsage, sentry map[int]int, capacity map[int]float64) feishuMessage {
	palette := "blue"
	switch w.kind {
	case weekly:
		palette = "turquoise"
	case monthly:
		palette = "purple"
	}
	card := &feishuCard{Header: cardHeader{Title: *plain("TeslaMate · " + w.title()), Template: palette}}

	const dateTime = "2006-01-02 15:04"
	endLayout := dateTime
	if w.start.Year() == w.end.Year() {
		endLayout = "01-02 15:04"
	}
	zone := w.end.Location().String()
	if zone == "Asia/Shanghai" {
		zone = "北京时间"
	}
	card.Elements = append(card.Elements, usageNote(w.start.Format(dateTime)+" → "+w.end.Format(endLayout)+" · "+zone))

	if len(rows) == 0 {
		card.Elements = append(card.Elements, cardElement{Tag: "div", Text: plain("未找到所选车辆。")})
	}
	var showAllocationNote, showSentryNote bool
	for i, row := range rows {
		if i > 0 {
			card.Elements = append(card.Elements, cardElement{Tag: "hr"})
		}
		name := strings.Join(strings.Fields(row.name), " ")
		if name == "" {
			name = fmt.Sprintf("车辆 #%d", row.id)
		}
		card.Elements = append(card.Elements, cardElement{Tag: "div", Text: plain(name)})

		points := sentry[row.id]
		if row.drives == 0 && row.charges == 0 && points == 0 {
			card.Elements = append(card.Elements, cardElement{Tag: "div", Text: plain("本期暂无行驶、充电或哨兵掉电记录。")})
			continue
		}
		if row.drives > 0 {
			card.Elements = append(card.Elements, usageDrivingMetrics(row))
		}
		if row.charges > 0 || points > 0 {
			card.Elements = append(card.Elements, usageParkingMetrics(row, points, capacity[row.id]))
		}
		showAllocationNote = showAllocationNote || row.drives > 0 || row.charges > 0
		showSentryNote = showSentryNote || points > 0
	}
	var notes []string
	if showAllocationNote {
		notes = append(notes, "跨界行程与充电按重叠时长分摊。")
	}
	if showSentryNote {
		notes = append(notes, "哨兵开启期间的掉电可能包含其他停车用电。")
	}
	if len(notes) > 0 {
		card.Elements = append(card.Elements, usageNote(strings.Join(notes, " ")))
	}
	return feishuMessage{Type: "interactive", Card: card}
}

func usageDrivingMetrics(row vehicleUsage) cardElement {
	minutes := int(row.drivingSeconds/60 + 0.5)
	duration := fmt.Sprintf("%d 分钟", minutes)
	if minutes >= 60 {
		duration = fmt.Sprintf("%d 小时 %d 分", minutes/60, minutes%60)
	}
	distance := "暂无数据"
	distanceDetail := fmt.Sprintf("%d 段行程 · %s", row.drives, duration)
	if row.distanceDrives > 0 {
		distance = fmt.Sprintf("%.2f km", row.distanceKM)
		if row.distanceDrives < row.drives {
			distanceDetail += fmt.Sprintf("\n里程覆盖 %d/%d 段", row.distanceDrives, row.drives)
		}
	}
	energy, energyDetail := "暂无数据", ""
	if row.energyDrives > 0 {
		energy = fmt.Sprintf("约 %.2f kWh", row.drivingKWh)
		var details []string
		if row.energyDistanceKM > 0 {
			details = append(details, fmt.Sprintf("平均 %.0f Wh/km", row.energyWithDistanceKWh*1000/row.energyDistanceKM))
		}
		if row.energyDrives < row.drives {
			details = append(details, fmt.Sprintf("耗电覆盖 %d/%d 段", row.energyDrives, row.drives))
		}
		energyDetail = strings.Join(details, "\n")
	}
	return usageMetricRow(
		usageMetric("行驶里程", distance, distanceDetail),
		usageMetric("行驶净耗电", energy, energyDetail),
	)
}

func usageParkingMetrics(row vehicleUsage, points int, capacity float64) cardElement {
	charge, chargeDetail := "无充电记录", ""
	if row.charges > 0 {
		charge, chargeDetail = "暂无数据", fmt.Sprintf("%d 次充电", row.charges)
		if row.energyCharges > 0 {
			charge = fmt.Sprintf("%.2f kWh", row.chargedKWh)
			if row.energyCharges < row.charges {
				chargeDetail += fmt.Sprintf("\n电量覆盖 %d/%d 次", row.energyCharges, row.charges)
			}
		}
	}
	drain, drainDetail := "暂无记录", ""
	if points > 0 {
		drain = fmt.Sprintf("%d 个百分点", points)
		if capacity > 0 {
			drainDetail = fmt.Sprintf("约 %.2f kWh", capacity*float64(points)/100)
		}
	}
	return usageMetricRow(
		usageMetric("充入电量", charge, chargeDetail),
		usageMetric("哨兵停车掉电", drain, drainDetail),
	)
}

func usageMetric(label, value, detail string) cardColumn {
	content := "<font color='grey'>" + label + "</font>\n**" + value + "**"
	if detail != "" {
		content += "\n" + detail
	}
	return cardColumn{Tag: "column", Width: "weighted", Weight: 1,
		Elements: []cardElement{{Tag: "markdown", Content: content}},
	}
}

func usageMetricRow(left, right cardColumn) cardElement {
	return cardElement{Tag: "column_set", FlexMode: "bisect", BackgroundStyle: "grey", Columns: []cardColumn{left, right}}
}

func usageNote(text string) cardElement {
	return cardElement{Tag: "note", Notes: []cardText{*plain(text)}}
}

func sampleUsageReport(now time.Time) feishuMessage {
	row := vehicleUsage{
		id: 1, name: "示例车辆 · 演示数据", drives: 32, distanceDrives: 32, energyDrives: 32,
		distanceKM: 386.42, drivingSeconds: (11*60 + 28) * 60,
		drivingKWh: 61.52, energyDistanceKM: 386.42, energyWithDistanceKWh: 61.52,
		charges: 3, energyCharges: 3, chargedKWh: 48.2,
	}
	return formatUsageReport(latestReport(monthly, now), []vehicleUsage{row}, map[int]int{1: 3}, map[int]float64{1: 60})
}
