package main

import (
	"database/sql"
	"fmt"
	"math"
	"strings"
	"time"
)

type usageComparison struct {
	vehicles map[int]vehicleUsage
	sentry   map[int]int
}

func newUsageComparison(rows []vehicleUsage, sentry map[int]int) *usageComparison {
	comparison := &usageComparison{vehicles: make(map[int]vehicleUsage, len(rows)), sentry: sentry}
	for _, row := range rows {
		comparison.vehicles[row.id] = row
	}
	return comparison
}

func formatUsageReport(w reportWindow, rows []vehicleUsage, sentry map[int]int, capacity map[int]float64, comparison *usageComparison) feishuCard {
	palette := "blue"
	switch w.kind {
	case yearly:
		palette = "green"
	case weekly:
		palette = "turquoise"
	case monthly:
		palette = "purple"
	}
	card := newTeslaMateCard(w.title(), palette)

	const dateTime = "2006-01-02 15:04"
	endLayout := dateTime
	if w.start.Year() == w.end.Year() {
		endLayout = "01-02 15:04"
	}
	zone := w.end.Location().String()
	if zone == "Asia/Shanghai" {
		zone = "北京时间"
	}
	card.Elements = append(card.Elements, cardNote(w.start.Format(dateTime)+" → "+w.end.Format(endLayout)+" · "+zone))

	if len(rows) == 0 {
		card.Elements = append(card.Elements, cardElement{Tag: "div", Text: plain("未找到所选车辆。")})
	}
	var showAllocationNote, showSentryNote, showCostNote, showChargeGroups bool
	var showCapacityNote bool
	for i, row := range rows {
		if i > 0 {
			card.Elements = append(card.Elements, cardElement{Tag: "hr"})
		}
		name := strings.Join(strings.Fields(row.name), " ")
		if name == "" {
			name = fmt.Sprintf("车辆 #%d", row.id)
		}
		if row.drives > 0 && row.distanceDrives == row.drives && row.drivingSeconds > 0 {
			name += fmt.Sprintf("  ·  平均时速 %.1f km/h", row.distanceKM*3600/row.drivingSeconds)
		}
		card.Elements = append(card.Elements, cardElement{Tag: "div", Text: plain(name)})

		points := sentry[row.id]
		if row.drives == 0 && row.charges == 0 && points == 0 && row.standbyDrain.points == 0 {
			card.Elements = append(card.Elements, cardElement{Tag: "div", Text: plain("本期暂无行驶、充电或停车掉电记录。")})
		}
		if row.drives > 0 {
			card.Elements = append(card.Elements, usageDrivingMetrics(row))
			card.Elements = append(card.Elements, row.insights...)
		}
		if row.charges > 0 || points > 0 {
			card.Elements = append(card.Elements, usageParkingMetrics(row, points, capacity[row.id]))
		}
		if row.standbyDrain.points > 0 {
			content := fmt.Sprintf("哨兵关闭停车掉电　**%d%%**", row.standbyDrain.points)
			if detail := parkingRangeDetail(row.standbyDrain); detail != "" {
				content += "\n" + detail
			}
			card.Elements = append(card.Elements, cardElement{Tag: "markdown", Content: content})
		}
		if w.kind != daily && row.costCharges > 0 {
			card.Elements = append(card.Elements, usageCostMetrics(row))
			showCostNote = true
		}
		if row.homeEstimate.sessions > 0 {
			card.Elements = append(card.Elements, cardNote(row.homeEstimate.line()))
		}
		if len(row.chargingKinds) > 0 {
			appendChargeGroups(&card, row.chargingKinds)
			showChargeGroups = true
		}
		if comparison != nil {
			if previous, ok := comparison.vehicles[row.id]; ok {
				if content := usageChanges(w.kind, row, previous, points, comparison.sentry[row.id]); content != "" {
					card.Elements = append(card.Elements, cardElement{Tag: "markdown", Content: content})
				}
			}
		}
		showAllocationNote = showAllocationNote || row.drives > 0 || row.charges > 0
		showSentryNote = showSentryNote || points > 0
		if row.battery != nil && appendBatteryUsage(&card, w, *row.battery) {
			showCapacityNote = true
		}
	}
	var notes []string
	if showAllocationNote {
		notes = append(notes, "跨界行程与充电按重叠时长分摊。")
	}
	if showSentryNote {
		notes = append(notes, "哨兵开启期间的掉电可能包含其他停车用电。")
	}
	if showCostNote {
		notes = append(notes, "充电费按本期记账支出与行驶里程折算。")
	}
	if showChargeGroups {
		notes = append(notes, "分类仅计已结束充电，均价取费用和电量齐全的记录。")
	}
	if showCapacityNote {
		notes = append(notes, "容量与满电续航为估算值，受温度和采样影响。")
	}
	if len(notes) > 0 {
		card.Elements = append(card.Elements, cardNote(strings.Join(notes, " ")))
	}
	return card
}

func usageDrivingMetrics(row vehicleUsage) cardElement {
	minutes := int(row.drivingSeconds/60 + 0.5)
	distance := "暂无数据"
	distanceDetail := fmt.Sprintf("%d 段行程 · %s", row.drives, formatDurationMinutes(minutes))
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
	return metricRow(
		metricColumn("行驶里程", distance, distanceDetail),
		metricColumn("行驶净耗电", energy, energyDetail),
	)
}

func usageCostMetrics(row vehicleUsage) cardElement {
	detail := fmt.Sprintf("费用覆盖 %d/%d 次充电", row.costCharges, row.charges)
	per100, perKM := "暂无完整数据", ""
	if row.costCharges == row.charges && row.drives == row.distanceDrives && row.distanceKM > 0 {
		perKM = fmt.Sprintf("%.3f / km", row.chargeCost/row.distanceKM)
		per100 = fmt.Sprintf("%.2f / 100 km", 100*row.chargeCost/row.distanceKM)
	}
	return metricRow(
		metricColumn("已记录充电费用", fmt.Sprintf("%.2f", row.chargeCost), detail),
		metricColumn("每百公里充电费", per100, perKM),
	)
}

func usageChanges(kind reportKind, row, previous vehicleUsage, points, previousPoints int) string {
	var changes []string
	if (row.drives > 0 || previous.drives > 0) && row.drives == row.distanceDrives && previous.drives == previous.distanceDrives {
		changes = append(changes, "行驶里程 "+formatUsageDelta(row.distanceKM-previous.distanceKM, 2, " km"))
	}
	if row.energyDistanceKM > 0 && previous.energyDistanceKM > 0 &&
		row.energyDrives == row.drives && previous.energyDrives == previous.drives &&
		row.distanceDrives == row.drives && previous.distanceDrives == previous.drives {
		delta := 1000 * (row.energyWithDistanceKWh/row.energyDistanceKM - previous.energyWithDistanceKWh/previous.energyDistanceKM)
		changes = append(changes, "平均能耗 "+formatUsageDelta(delta, 0, " Wh/km"))
	}
	switch {
	case points > 0 && previousPoints > 0:
		changes = append(changes, "哨兵停车掉电 "+formatUsageDelta(float64(points-previousPoints), 0, "%"))
	case points > 0:
		changes = append(changes, "哨兵停车掉电上期暂无记录")
	case previousPoints > 0:
		changes = append(changes, fmt.Sprintf("哨兵停车掉电本期暂无记录，上期 %d%%", previousPoints))
	}
	if len(changes) == 0 {
		return ""
	}
	label := "较上周"
	if kind == yearly {
		label = "较上年"
	}
	if kind == monthly {
		label = "较上月"
	}
	return "**" + label + "**\n" + strings.Join(changes, "\n")
}

func formatUsageDelta(delta float64, decimals int, suffix string) string {
	if math.Round(delta*math.Pow10(decimals)) == 0 {
		return "持平"
	}
	return fmt.Sprintf("%+.*f%s", decimals, delta, suffix)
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
		drain = fmt.Sprintf("%d%%", points)
		if capacity > 0 {
			drainDetail = fmt.Sprintf("约 %.2f kWh", capacity*float64(points)/100)
		}
		if detail := parkingRangeDetail(row.sentryDrain); detail != "" {
			if drainDetail != "" {
				drainDetail += "\n"
			}
			drainDetail += detail
		}
	}
	return metricRow(
		metricColumn("充入电量", charge, chargeDetail),
		metricColumn("哨兵停车掉电", drain, drainDetail),
	)
}

func parkingRangeDetail(total parkingDrainTotal) string {
	if total.rangePoints == 0 {
		return ""
	}
	detail := "表显续航" + ratedRangeDelta(total.rangeKM)
	if total.rangePoints < total.points {
		detail += fmt.Sprintf("（覆盖掉电 %d%%，累计掉电 %d%%）", total.rangePoints, total.points)
	}
	return detail
}

func sampleUsageReport(now time.Time) feishuCard {
	window := latestReport(monthly, now)
	row := vehicleUsage{
		id: 1, name: "示例车辆 · 演示数据", drives: 32, distanceDrives: 32, energyDrives: 32,
		charges: 3, energyCharges: 3, chargedKWh: 48.2, costCharges: 3, chargeCost: 53.4,
		sentryDrain:  parkingDrainTotal{points: 3, rangePoints: 3, rangeKM: -15.5},
		standbyDrain: parkingDrainTotal{points: 4, rangePoints: 4, rangeKM: -20},
		battery: &batteryUsage{
			firstAt: sql.NullTime{Time: window.start.Add(2 * time.Hour), Valid: true},
			lastAt:  sql.NullTime{Time: window.end.Add(-3 * time.Hour), Valid: true},
			first:   sql.Null[int]{V: 84, Valid: true}, last: sql.Null[int]{V: 67, Valid: true},
			min: sql.Null[int]{V: 28, Valid: true}, max: sql.Null[int]{V: 89, Valid: true},
			usable:     sql.Null[int]{V: 65, Valid: true},
			firstRange: sql.NullFloat64{Float64: 329.5, Valid: true}, lastRange: sql.NullFloat64{Float64: 262.1, Valid: true},
			capacity: sql.NullFloat64{Float64: 59.1, Valid: true}, capacitySamples: 8,
		},
		chargingKinds: []chargeGroup{
			{category: "home", sessions: 2, metered: 2, priced: 2, paired: 2, added: 30.2, cost: 21, delta: 3, pricedKWh: 33.2, matchedCost: 21},
			{category: "supercharger", sessions: 1, metered: 1, priced: 1, added: 18, cost: 32.4, pricedKWh: 18, matchedCost: 32.4},
		},
	}
	row.battery.full = sql.NullFloat64{Float64: 394, Valid: true}
	row.battery.previousFull = sql.NullFloat64{Float64: 397, Valid: true}
	row.battery.previousCapacity = sql.NullFloat64{Float64: 59.55, Valid: true}
	var examples []driveSample

	for i := 0; i < row.drives; i++ {
		start := window.start.AddDate(0, 0, i*28/row.drives).Add(time.Duration(8+6*(i%2)) * time.Hour)
		distance := 8.0 + float64((7*i)%9)
		kwh := distance * (.14 + float64(i%5)/100)
		duration := time.Duration(17+i%10) * time.Minute
		row.distanceKM += distance
		row.drivingKWh += kwh
		row.drivingSeconds += duration.Seconds()
		examples = append(examples, driveSample{historicalDrive: historicalDrive{start: start, end: start.Add(duration), origin: "家", destination: "公司", distance: sql.NullFloat64{Float64: distance, Valid: true}, energy: sql.NullFloat64{Float64: kwh, Valid: true}}, gps: distance, drop: distance * 1.16})
	}
	row.energyDistanceKM, row.energyWithDistanceKWh = row.distanceKM, row.drivingKWh
	row.insights = driveInsights(examples, window, row, rangeThresholds{})
	previous := vehicleUsage{id: 1, drives: 24, energyDrives: 24, distanceDrives: 24,
		distanceKM: 338.22, energyDistanceKM: 338.22, energyWithDistanceKWh: 59.19}
	return formatUsageReport(window, []vehicleUsage{row}, map[int]int{1: 3}, map[int]float64{1: 60},
		newUsageComparison([]vehicleUsage{previous}, map[int]int{1: 5}))
}
