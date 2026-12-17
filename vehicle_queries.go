package main

import (
	"context"
	"fmt"
	"math"
	"net/url"
	"strconv"
	"strings"
	"time"
)

type softwareStatus struct {
	current, target, progress string
	download, install         int
}

func (s softwareStatus) line() string {
	var parts []string
	if s.current != "" {
		parts = append(parts, "当前 "+s.current)
	}
	if s.target != "" && s.target != s.current {
		parts = append(parts, "目标 "+s.target)
	}
	if s.progress != "" {
		parts = append(parts, s.progress)
	}
	return strings.Join(parts, " · ")
}

type vehicleTelemetry struct {
	heading, elevation     *float64
	inside, outside, speed *float64
	fixAt, parkedAt        time.Time
	software               softwareStatus
	healthy                *bool
	healthAlerted          bool
}

func temperature(value string) *float64 {
	n, err := strconv.ParseFloat(value, 64)
	if err != nil || math.IsNaN(n) || n < -100 || n > 120 {
		return nil
	}
	return &n
}

// Only notify on crossing a milestone. Retained values establish a baseline.
func (v *vehicleTelemetry) apply(field, value string, retained bool) bool {
	s := &v.software
	switch field {
	case "inside_temp":
		v.inside = temperature(value)
	case "outside_temp":
		v.outside = temperature(value)
	case "version":
		s.current = value
	case "update_version":
		if s.target != "" && s.target != value {
			s.download, s.install, s.progress = 0, 0, ""
		}
		s.target = value
	case "download_perc", "install_perc":
		pct := nonnegativeReading(value)
		if pct == nil || *pct > 100 {
			return false
		}
		label, previous := "下载", &s.download
		if field == "install_perc" {
			label, previous = "安装", &s.install
		}
		current := int(*pct)
		if current == 0 {
			return false
		}
		old := *previous
		if current <= old {
			return false
		}
		*previous = current
		s.progress = fmt.Sprintf("%s %d%%", label, current)
		return !retained && ((old < 50 && current >= 50) || (old < 100 && current == 100))
	}
	return false
}

type drainWatches struct {
	sentry, standby sentryWatch
	restored        bool
	saved           time.Time
	session         parkingSession
}
type parkingObservation struct {
	mode    string
	started time.Time
	points  int
}

func (w sentryWatch) observation() parkingObservation {
	label := "哨兵开启"
	if w.standby {
		label = "哨兵关闭"
	}
	return parkingObservation{label, w.startedAt, w.baseline - w.floor}
}

func (car *vehicle) snapshot(watches *drainWatches) vehicleSnapshot {
	v := vehicleSnapshot{id: car.id, name: car.name, state: car.state, offline: car.offline, battery: car.battery, batteryAt: car.batteryAt, ratedRangeKM: car.ratedRangeKM, charge: car.charge,
		telemetry: car.telemetry, tires: car.tires, odometer: car.odometerKM, fix: car.lastFix, nav: car.navigation}
	if car.geofence != nil {
		v.fence = *car.geofence
	}
	if car.active != nil {
		r := car.active.mapSnapshot()
		r.live = car.active.live
		v.route = &r
		v.startBattery = car.active.metrics.start.battery
	}
	if locked, ok := car.parking.sensors["locked"]; ok {
		v.locked = &locked
	}
	v.sensors = map[string]bool{}
	for k, x := range car.parking.sensors {
		v.sensors[k] = x
	}
	v.issues = car.parking.issues()
	_, doors := car.parking.sensors["doors_open"]
	_, windows := car.parking.sensors["windows_open"]
	v.doorsKnown = doors && windows
	if watches != nil {
		v.session = watches.session
		for _, w := range []*sentryWatch{&watches.sentry, &watches.standby} {
			if w.modeKnown && !w.standby {
				mode := w.mode
				v.sentry = &mode
			}
			if w.tracking() && w.hasBaseline {
				v.parking = w.observation()
			}
		}
	}
	return v
}

func boolLabel(value *bool, yes, no string) string {
	if value == nil {
		return "未知"
	}
	if *value {
		return yes
	}
	return no
}

func (v vehicleSnapshot) appendTires(card *feishuCard) {
	var columns []cardColumn
	for i, w := range v.tires.wheels {
		value, detail := "暂无读数", ""
		if w.pressure != nil {
			value = fmt.Sprintf("%.2f bar", *w.pressure)
		}
		if w.warning {
			detail = "<font color='red'>胎压告警</font>"
		}
		columns = append(columns, metricColumn(tireWheels[i].name, value, detail))
	}
	card.Elements = append(card.Elements, metricRow(columns[0], columns[1]), metricRow(columns[2], columns[3]))
}

func (v vehicleSnapshot) appendStatus(card *feishuCard) {
	lock := boolLabel(v.locked, "已上锁", "未上锁")
	doors := "门窗状态未知"
	if v.doorsKnown {
		doors = "门窗已关"
	}
	var issues []string
	for _, s := range v.issues {
		if s != "车辆未锁" {
			issues = append(issues, s)
		}
	}
	if len(issues) > 0 {
		doors = strings.Join(issues, " · ")
	}
	card.Elements = append(card.Elements, metricRow(metricColumn("车辆防护", lock, doors), metricColumn("哨兵模式", boolLabel(v.sentry, "开启", "关闭"), boolLabel(v.charge.plugged, "已插枪", "未插枪"))))
	t := v.telemetry
	var parts []string
	if t.inside != nil {
		parts = append(parts, fmt.Sprintf("车内 %.1f°C", *t.inside))
	}
	if t.outside != nil {
		parts = append(parts, fmt.Sprintf("车外 %.1f°C", *t.outside))
	}
	if v.odometer != nil {
		parts = append(parts, fmt.Sprintf("总里程 %.1f km", *v.odometer))
	}
	if len(parts) > 0 {
		card.Elements = append(card.Elements, cardNote(strings.Join(parts, " · ")))
	}
	v.appendTires(card)
	if s := t.software.line(); s != "" {
		card.Elements = append(card.Elements, cardNote(s))
	}
	if t.healthy != nil && !*t.healthy {
		card.Elements = append(card.Elements, cardNote("TeslaMate 车辆采集异常"))
	}
}

func (v vehicleSnapshot) appendPosition(ctx context.Context, card *feishuCard, style mapStyle, now time.Time) {
	if style.private {
		card.Elements = append(card.Elements, cardNote("隐私保护中，已隐藏位置。"))
		return
	}
	if v.fix == nil {
		if v.fence != "" {
			card.Elements = append(card.Elements, cardElement{Tag: "div", Text: plain("最近位置 · " + v.fence)})
		} else {
			card.Elements = append(card.Elements, cardNote("暂无车辆定位"))
		}
		return
	}
	fix := &gpsFix{*v.fix, v.telemetry.fixAt}
	lookup, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	name := tripPlaceNames(lookup, style.amap, fix, nil, v.fence, "")[0]
	card.Elements = append(card.Elements, cardElement{Tag: "div", Text: plain("最近位置 · " + name)})
	if !v.telemetry.parkedAt.IsZero() && parked(v.state) && !v.offline {
		card.Elements = append(card.Elements, cardNote("停车 "+durationLabel(now.Sub(v.telemetry.parkedAt))))
	}
	appendEventTime(card, "收到定位", fix.at, now.Location())
	link := routeMapButtons(&tripMap{first: fix}, nil, nil, [2]string{}, mapStyle{amap: style.amap})[0]
	link.Text = plain("查看位置")
	nav := "https://www.openstreetmap.org/directions?to=" + url.QueryEscape(fmt.Sprintf("%f,%f", v.fix.lat, v.fix.lon))
	if gcj02(*v.fix) != *v.fix {
		nav = "https://uri.amap.com/navigation?" + url.Values{"to": {mapLocation(gcj02(*v.fix)) + ",车辆位置"}, "mode": {"walk"}, "coordinate": {"gaode"}, "callnative": {"1"}}.Encode()
	}
	card.Elements = append(card.Elements, cardElement{Tag: "action", Actions: []cardElement{link, {Tag: "button", Type: "primary", Text: plain("导航到车辆"), URL: nav}}})
}

func (v vehicleSnapshot) appendLiveTrip(card *feishuCard, connected bool, style mapStyle, now time.Time) {
	if !connected || v.offline {
		card.Elements = append(card.Elements, cardNote("连接中断，实时轨迹暂停更新。"))
		return
	}
	if v.route == nil {
		card.Elements = append(card.Elements, cardNote("当前没有进行中的行程。"))
		return
	}
	r := *v.route
	r.ended = now
	legs, km, levels := r.energyLegs(style.lowWhKM, style.highWhKM)
	speed, dist := "暂无读数", "暂无定位"
	if len(legs) > 0 {
		dist = fmt.Sprintf("%.2f km", km)
	}
	if v.telemetry.speed != nil && r.last != nil && now.Sub(r.last.at) <= maxGPSGap {
		speed = fmt.Sprintf("%.0f km/h", *v.telemetry.speed)
	}
	battery, _ := batteryChange(v.startBattery, v.battery)
	card.Elements = append(card.Elements, metricRow(metricColumn("已记录 GPS 里程", dist, durationLabel(now.Sub(r.started))), metricColumn("最近车速", speed, "电量变化 "+battery)))
	if kwh := r.measuredEnergy(); kwh != nil {
		card.Elements = append(card.Elements, cardNote(fmt.Sprintf("估算净耗电 %.2f kWh", *kwh)))
	}
	if r.partial || r.gaps > 0 {
		card.Elements = append(card.Elements, cardNote("轨迹不完整，仅统计收到的路段。"))
	}
	if v.nav != nil && !style.private {
		appendNavigation(card, v.nav)
	}
	if button, ok := style.pages.button(v.route, legs, levels, [2]string{}, style); ok {
		card.Elements = append(card.Elements, cardElement{Tag: "action", Actions: []cardElement{button}})
	}
}

func (v vehicleSnapshot) appendParking(card *feishuCard, now time.Time) {
	p := v.parking
	if p.started.IsZero() {
		card.Elements = append(card.Elements, cardNote("哨兵"+boolLabel(v.sentry, "开启", "关闭")+" · 暂无连续停车观测"))
		return
	}
	d := now.Sub(p.started)
	rate := "观测不足 1 分钟"
	if d >= time.Minute {
		rate = fmt.Sprintf("平均 %.2f%%/小时", float64(p.points)/d.Hours())
	}
	card.Elements = append(card.Elements, metricRow(metricColumn(p.mode, durationLabel(d), "连续观测"), metricColumn("累计停车掉电", fmt.Sprintf("%d%%", p.points), rate)))
}
