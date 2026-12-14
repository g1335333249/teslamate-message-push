package main

import (
	"fmt"
	"math"
	"strings"
	"time"
)

var chargeTopics = []string{
	"charging_state", "charge_limit_soc", "charge_energy_added", "scheduled_charging_start_time", "plugged_in",
}

type chargingPowerDrop struct {
	referenceKW, currentKW float64
	duration               time.Duration
}

type chargingPowerWatch struct {
	referenceKW float64
	referenceAt time.Time
	lowSince    time.Time
	notified    bool
}

// TeslaMate publishes changes to retained charging fields. Subsequent changes
// in the session's cumulative energy confirm that a low reading is still relevant.
func (w *chargingPowerWatch) observe(car *vehicle, field string, now time.Time) *chargingPowerDrop {
	c := &car.charge
	if w.notified || car.state != "charging" || c.status != "Charging" ||
		car.battery == nil || c.target == nil || *car.battery > 75 || *c.target-*car.battery < 10 ||
		(c.plugged != nil && !*c.plugged) || c.powerKW == nil || *c.powerKW <= 0 {
		w.lowSince = time.Time{}
		return nil
	}
	power := *c.powerKW
	if field == "charger_power" && (w.referenceKW == 0 || power > w.referenceKW ||
		(power <= w.referenceKW/2 && now.Sub(w.referenceAt) < time.Minute)) {
		w.referenceKW, w.referenceAt = power, now
	}
	if w.referenceKW < 6 || power > w.referenceKW/2 {
		w.lowSince = time.Time{}
		return nil
	}
	if field == "charger_power" && w.lowSince.IsZero() {
		w.lowSince = now
	}
	if (field != "charger_power" && (field != "charge_energy_added" || c.energy == nil || *c.energy <= 0)) ||
		w.lowSince.IsZero() || now.Sub(w.lowSince) < 3*time.Minute {
		return nil
	}
	w.notified = true
	return &chargingPowerDrop{referenceKW: w.referenceKW, currentKW: power, duration: now.Sub(w.lowSince)}
}

func appendChargingProgress(card *feishuCard, car vehicleSnapshot, connected bool, now time.Time) {
	c := car.charge
	charging := connected && !car.offline && (c.plugged == nil || *c.plugged) && car.state == "charging" && (c.status == "" || c.status == "Charging" || c.status == "Starting")
	status := "充电状态未知"
	switch {
	case !connected:
		status = "MQTT 已断线"
	case car.offline || car.state == "offline":
		status = "车辆离线"
	case charging:
		status = "充电中"
	case c.plugged != nil && !*c.plugged:
		status = "未插枪"
	case c.status == "Complete":
		status = "充电已完成"
	case c.schedule.After(now):
		status = "等待预约充电"
	case c.status == "NoPower":
		status = "已插枪，充电无供电"
	case c.status == "Stopped":
		status = "充电已停止"
	case c.plugged != nil && *c.plugged:
		status = "已插枪"
	}
	card.Elements = append(card.Elements, cardElement{Tag: "div", Text: plain(displayCar(car.id, car.name) + " · " + status)})
	appendChargeReadings(card, car, charging, connected && !car.offline && car.state != "offline", now)
}

func appendChargeReadings(card *feishuCard, car vehicleSnapshot, charging, connected bool, now time.Time) {
	c := car.charge
	if !connected {
		if car.battery != nil {
			card.Elements = append(card.Elements, cardNote(fmt.Sprintf("上次电量 %d%%", *car.battery)))
		}
		appendEventTime(card, "电量记录", car.batteryAt, now.Location())
		return
	}
	if car.battery != nil {
		card.Elements = append(card.Elements, chargeBar(car.battery, c.target))
	}
	rated := "暂无读数"
	var batteryDetail []string
	if c.target != nil && car.battery == nil {
		batteryDetail = append(batteryDetail, fmt.Sprintf("目标 %d%%", *c.target))
	}
	if car.ratedRangeKM != nil {
		rated = fmt.Sprintf("%.1f km", *car.ratedRangeKM)
	}
	power, powerAt := "暂无读数", ""
	if charging && c.powerKW != nil {
		power = fmt.Sprintf("%.1f kW", *c.powerKW)
		if !c.powerAt.IsZero() {
			powerAt = "收到于 " + c.powerAt.In(now.Location()).Format("01-02 15:04")
		}
	}
	card.Elements = append(card.Elements, metricRow(
		metricColumn("表显续航", rated, strings.Join(batteryDetail, "\n")),
		metricColumn("最近上报充电功率", power, powerAt),
	))
	if charging && c.voltage != nil && c.current != nil {
		card.Elements = append(card.Elements, cardNote(fmt.Sprintf("%.0f V · %.1f A", *c.voltage, *c.current)))
	}
	if charging && c.energy != nil {
		card.Elements = append(card.Elements, cardNote(fmt.Sprintf("最近上报充入量 %.2f kWh", *c.energy)))
	}
	if connected && charging && c.finishEstimate.After(now) && (c.target == nil || car.battery == nil || *car.battery < *c.target) {
		minutes := int(math.Ceil(c.finishEstimate.Sub(now).Minutes()))
		card.Elements = append(card.Elements, metricText("预计达到目标", c.finishEstimate.In(now.Location()).Format("01-02 15:04"), "约剩 "+formatDurationMinutes(minutes)))
	}
	if c.schedule.After(now) && (c.plugged == nil || *c.plugged) {
		card.Elements = append(card.Elements, cardNote("预约开始 "+c.schedule.In(now.Location()).Format("01-02 15:04")))
	}
}
