package main

import (
	"context"
	"fmt"
	"strings"
	"time"
)

func (f feishu) sendEvent(ctx context.Context, item event, style mapStyle) error {
	if item.kind == driveStart || item.kind == driveEnd {
		return f.sendTrip(ctx, item, style, false)
	}
	return f.sendCard(ctx, formatVehicleAlert(item))
}

func formatVehicleAlert(item event) feishuCard {
	if item.custom != nil {
		return *item.custom
	}
	if item.kind == sentryEnergy && item.sentry != nil {
		return formatSentryAlert(item.vehicleName(), *item.sentry)
	}
	if item.kind == standbyDrain && item.sentry != nil {
		card := formatSentryAlert(item.vehicleName(), *item.sentry)
		card.Header.Title = *plain("TeslaMate · " + eventTitles[standbyDrain])
		card.Elements[len(card.Elements)-1] = cardNote("哨兵关闭期间观测到的停车掉电")
		return card
	}
	if item.charge != nil {
		return formatChargeCard(item.vehicleName(), item.kind, *item.charge, item.zone)
	}
	if item.fence != nil {
		return formatGeofenceCard(item.vehicleName(), *item.fence)
	}
	if item.kind == navigationLowBattery && item.navigation != nil && item.navigation.arrival != nil {
		return formatNavigationBatteryAlert(item)
	}
	if item.powerDrop != nil {
		card := newTeslaMateCard(eventTitles[chargePowerDrop], "orange")
		card.Elements = append(card.Elements,
			cardElement{Tag: "div", Text: plain(item.vehicleName())},
			metricRow(
				metricColumn("本次充电参考功率", fmt.Sprintf("%.1f kW", item.powerDrop.referenceKW), ""),
				metricColumn("最近上报功率", fmt.Sprintf("%.1f kW", item.powerDrop.currentKW), ""),
			),
			cardNote("已观测持续约 "+formatDurationMinutes(int(item.powerDrop.duration/time.Minute))+"。功率变化也可能来自车辆调节或充电桩限流。"),
		)
		appendEventTime(&card, "观测时间", item.occurredAt, item.zone)
		return card
	}
	if item.kind == loggerHealth {
		title, color := "车辆采集异常", "red"
		if item.recovered {
			title, color = "车辆采集恢复", "green"
		}
		card := newTeslaMateCard(title, color)
		card.Elements = append(card.Elements, cardElement{Tag: "div", Text: plain(item.vehicleName())})
		appendEventTime(&card, "观测时间", item.occurredAt, item.zone)
		return card
	}
	palette := "blue"
	switch item.kind {
	case chargeEnd:
		palette = "green"
	case lowBattery:
		palette = "red"
	case updateAvailable:
		palette = "purple"
	case sentryEnergy, parkingSafety:
		palette = "orange"
	case tirePressure:
		palette = "red"
	}
	card := newTeslaMateCard(eventTitles[item.kind], palette)
	card.Elements = append(card.Elements, cardElement{Tag: "div", Text: plain(item.vehicleName())})
	switch item.kind {
	case chargeStart:
		appendEventTime(&card, "开始时间", item.occurredAt, item.zone)
	case chargeEnd:
		appendEventTime(&card, "结束时间", item.occurredAt, item.zone)
	}
	if item.kind == updateAvailable && item.software.line() != "" {
		if item.software.progress != "" {
			card.Header.Title = *plain("TeslaMate · 软件更新进度")
		}
		card.Elements = append(card.Elements, cardElement{Tag: "div", Text: plain(item.software.line())})
	}
	if item.kind == parkingSafety {
		appendEventTime(&card, "检查时间", item.observedAt, item.zone)
		card.Elements = append(card.Elements, cardElement{Tag: "markdown", Content: "**" + strings.Join(item.parking, " · ") + "**"})
		return card
	}
	if item.kind == tirePressure {
		for _, alert := range item.tires {
			pressure := "暂无胎压读数"
			if alert.pressure != nil {
				pressure = fmt.Sprintf("**%.2f bar**", *alert.pressure)
			}
			card.Elements = append(card.Elements, cardElement{Tag: "markdown", Content: "**" + alert.wheel + "**　" + pressure})
		}
		return card
	}
	if item.kind == chargeStart && item.progress != nil {
		at := item.occurredAt
		if item.zone != nil {
			at = at.In(item.zone)
		}
		appendChargeReadings(&card, vehicleSnapshot{battery: item.battery, ratedRangeKM: item.ratedRangeKM, charge: *item.progress}, true, true, at)
		return card
	}
	if item.battery != nil {
		card.Elements = append(card.Elements, cardElement{
			Tag: "markdown", Content: fmt.Sprintf("最近上报电量　**%d%%**", *item.battery),
		})
	}
	if item.ratedRangeKM != nil {
		card.Elements = append(card.Elements, cardElement{
			Tag: "markdown", Content: fmt.Sprintf("表显续航　**%.1f km**", *item.ratedRangeKM),
		})
	}
	return card
}

func formatNavigationBatteryAlert(item event) feishuCard {
	card := newTeslaMateCard(eventTitles[navigationLowBattery], "red")
	card.Elements = append(card.Elements, cardElement{Tag: "div", Text: plain(item.vehicleName())})
	appendNavigation(&card, item.navigation)
	appendEventTime(&card, "观测时间", item.occurredAt, item.zone)
	return card
}

func appendNavigation(card *feishuCard, nav *activeNavigation) {
	if nav.name != "" {
		card.Elements = append(card.Elements, cardElement{Tag: "div", Text: plain("导航目的地　" + nav.name)})
	}
	var remaining []string
	if nav.km != nil {
		remaining = append(remaining, fmt.Sprintf("剩余 %.1f km", *nav.km))
	}
	if nav.minutes != nil {
		remaining = append(remaining, fmt.Sprintf("约 %.0f 分钟", *nav.minutes))
	}
	if nav.arrival != nil {
		card.Elements = append(card.Elements, metricText("预计到达电量", fmt.Sprintf("%g%%", *nav.arrival), strings.Join(remaining, " · ")))
	} else if len(remaining) > 0 {
		card.Elements = append(card.Elements, cardNote(strings.Join(remaining, " · ")))
	}
}

func appendEventTime(card *feishuCard, label string, at time.Time, zone *time.Location) {
	if at.IsZero() {
		return
	}
	if zone == nil {
		zone = time.Local
	}
	card.Elements = append(card.Elements, cardElement{Tag: "div", Text: plain(label + "　" + at.In(zone).Format("2006-01-02 15:04:05"))})
}

func formatChargeCard(name, kind string, summary chargeSummary, zone *time.Location) feishuCard {
	title, palette := "充电结束", "blue"
	if summary.reachedTarget() {
		title, palette = "充电完成", "green"
	} else if kind == chargeInterrupted {
		title, palette = "充电中断", "orange"
	}
	card := newTeslaMateCard(title, palette)
	card.Elements = append(card.Elements, cardElement{Tag: "div", Text: plain(name)})
	appendEventTime(&card, "开始时间", summary.start, zone)
	endLabel := "结束时间"
	if kind == chargeInterrupted {
		endLabel = "中断时间"
	}
	appendEventTime(&card, endLabel, summary.end, zone)
	var reason string
	switch {
	case summary.reachedTarget():
	case summary.futureSchedule:
		reason = "车辆已设置下次预约充电"
	case summary.status == "Disconnected" || summary.unplugged:
		reason = "已断开充电连接"
	case summary.status == "NoPower":
		reason = "车辆报告充电无供电"
	case summary.status == "Stopped" && summary.to != nil && summary.target != nil:
		reason = "车辆报告充电已停止，尚未达到目标电量"
	case summary.status == "Stopped":
		reason = "车辆报告充电已停止"
	}
	if reason != "" {
		card.Elements = append(card.Elements, cardElement{Tag: "markdown", Content: "**" + reason + "**"})
	}
	appendChargeMetrics(&card, summary)
	return card
}

func appendChargeMetrics(card *feishuCard, summary chargeSummary) {
	battery, target := "暂无读数", ""
	if summary.to != nil {
		battery = fmt.Sprintf("%d%%", *summary.to)
	}
	if summary.from != nil {
		battery = fmt.Sprintf("%d%% → %s", *summary.from, battery)
	}
	if summary.target != nil {
		target = fmt.Sprintf("目标 %d%%", *summary.target)
	}
	added, duration := "暂无记录", ""
	if summary.added != nil {
		added = fmt.Sprintf("%.2f kWh", *summary.added)
	}
	if summary.duration > 0 {
		duration = "用时 " + durationLabel(summary.duration)
	}
	card.Elements = append(card.Elements, metricRow(metricColumn("电量变化", battery, target), metricColumn("充入电量", added, duration)))
	value, detail := ratedRangeChange(summary.startRangeKM, summary.endRangeKM)
	card.Elements = append(card.Elements, metricText("表显续航", value, detail))
	if summary.used != nil && summary.added != nil && *summary.used >= *summary.added && *summary.used > 0 {
		card.Elements = append(card.Elements, metricRow(metricColumn("充电效率", fmt.Sprintf("%.1f%%", 100**summary.added / *summary.used), ""), metricColumn("充电损耗", fmt.Sprintf("%.2f kWh", *summary.used-*summary.added), "")))
	}
	if summary.cost != nil {
		label := "本次充电费用"
		if summary.estimated {
			label = "估算家充分时电费"
		}
		card.Elements = append(card.Elements, metricText(label, fmt.Sprintf("%.2f", *summary.cost), ""))
	}
	if summary.analysis != nil {
		summary.analysis.appendTo(card)
	}
}

func formatGeofenceCard(name string, alert geofenceAlert) feishuCard {
	title := "到达地点"
	if alert.arrived == "" {
		title = "离开地点"
	} else if alert.left != "" {
		title = eventTitles[geofenceChange]
	}
	card := newTeslaMateCard(title, "turquoise")
	card.Elements = append(card.Elements, cardElement{Tag: "div", Text: plain(name)})
	if alert.left != "" {
		card.Elements = append(card.Elements, cardElement{Tag: "div", Text: plain("离开 · " + alert.left)})
	}
	if alert.arrived != "" {
		card.Elements = append(card.Elements, cardElement{Tag: "div", Text: plain("到达 · " + alert.arrived)})
	}
	return card
}

func formatSentryAlert(name string, alert sentryAlert) feishuCard {
	card := newTeslaMateCard(eventTitles[sentryEnergy], "orange")
	points := alert.from - alert.to
	highlight := fmt.Sprintf("**下降%d%%**", points)
	if alert.capacity > 0 {
		highlight += fmt.Sprintf("　·　估算耗电 **%.2f kWh**", alert.capacity*float64(points)/100)
	}
	if alert.duration > 0 {
		total := alert.total
		if total == 0 {
			total = points
		}
		highlight += fmt.Sprintf("\n已观测 %s · 累计下降 %d%%", durationLabel(alert.duration), total)
		if alert.duration >= time.Minute {
			highlight += fmt.Sprintf(" · 平均 %.2f%%/小时", float64(total)/alert.duration.Hours())
		}
	}
	value, detail := ratedRangeChange(alert.fromRangeKM, alert.toRangeKM)
	card.Elements = []cardElement{
		{Tag: "div", Text: plain(name)},
		{Tag: "markdown", Content: highlight},
		metricRow(
			metricColumn("本次起算电量", fmt.Sprintf("%d%%", alert.from), ""),
			metricColumn("最新电量", fmt.Sprintf("%d%%", alert.to), ""),
		),
		metricText("表显续航", value, detail),
		cardNote("停车且开启哨兵期间观测到的掉电，可能包含其他停车用电。"),
	}
	return card
}

func sampleSentryCard() feishuCard {
	fromRange, toRange := 420.0, 404.5
	return formatSentryAlert("演示车辆 · 模拟数据", sentryAlert{from: 80, to: 77, capacity: 60, fromRangeKM: &fromRange, toRangeKM: &toRange})
}

func connectionTestCard() feishuCard {
	card := newTeslaMateCard("飞书通知测试", "green")
	card.Elements = []cardElement{{Tag: "div", Text: plain("飞书群机器人连接正常。")}}
	return card
}
