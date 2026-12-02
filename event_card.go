package main

import (
	"context"
	"fmt"
)

func (f feishu) sendEvent(ctx context.Context, item event, style mapStyle) error {
	if item.kind == driveStart || item.kind == driveEnd {
		return f.sendTrip(ctx, item, style, false)
	}
	return f.sendCard(ctx, formatVehicleAlert(item))
}

func formatVehicleAlert(item event) feishuCard {
	if item.kind == sentryEnergy && item.sentry != nil {
		return formatSentryAlert(item.vehicleName(), *item.sentry)
	}
	palette := "blue"
	switch item.kind {
	case chargeEnd:
		palette = "green"
	case lowBattery:
		palette = "red"
	case updateAvailable:
		palette = "purple"
	case sentryEnergy:
		palette = "orange"
	}
	card := newTeslaMateCard(eventTitles[item.kind], palette)
	card.Elements = append(card.Elements, cardElement{Tag: "div", Text: plain(item.vehicleName())})
	if item.battery != nil {
		card.Elements = append(card.Elements, cardElement{
			Tag: "markdown", Content: fmt.Sprintf("最近上报电量　**%d%%**", *item.battery),
		})
	}
	return card
}

func formatSentryAlert(name string, alert sentryAlert) feishuCard {
	card := newTeslaMateCard(eventTitles[sentryEnergy], "orange")
	points := alert.from - alert.to
	highlight := fmt.Sprintf("**下降 %d 个百分点**", points)
	if alert.capacity > 0 {
		highlight += fmt.Sprintf("　·　估算耗电 **%.2f kWh**", alert.capacity*float64(points)/100)
	}
	card.Elements = []cardElement{
		{Tag: "div", Text: plain(name)},
		{Tag: "markdown", Content: highlight},
		metricRow(
			metricColumn("本次起算电量", fmt.Sprintf("%d%%", alert.from), ""),
			metricColumn("最新电量", fmt.Sprintf("%d%%", alert.to), ""),
		),
		cardNote("停车且开启哨兵期间观测到的掉电，可能包含其他停车用电。"),
	}
	return card
}

func sampleSentryCard() feishuCard {
	return formatSentryAlert("演示车辆 · 模拟数据", sentryAlert{from: 80, to: 77, capacity: 60})
}

func connectionTestCard() feishuCard {
	card := newTeslaMateCard("飞书通知测试", "green")
	card.Elements = []cardElement{{Tag: "div", Text: plain("飞书群机器人连接正常。")}}
	return card
}
