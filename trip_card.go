package main

import (
	"context"
	"fmt"
	"log"
	"net/url"
	"time"
)

func (f feishu) sendTrip(ctx context.Context, item event, style mapStyle, requireImage bool) error {
	card, err := f.tripCard(ctx, item, style, requireImage)
	if err != nil {
		return err
	}
	return f.sendCard(ctx, card)
}

func (f feishu) tripCard(ctx context.Context, item event, style mapStyle, requireImage bool) (feishuCard, error) {
	card := newTeslaMateCard(eventTitles[item.kind], "blue")
	if style.private {
		f.images = nil
		item.navigation = nil
	}
	details := item.vehicleName()
	m := item.tripMetrics
	if item.kind == driveEnd && item.battery != nil && (m == nil || m.start.battery == nil || m.end.battery == nil) {
		details += fmt.Sprintf("\n最近一次上报电量：%d%%", *item.battery)
	}
	route := item.route
	if route == nil {
		route = &tripMap{}
	}
	start, end := route.started, route.ended
	if route.partial {
		start = time.Time{}
	}
	if m != nil && !m.startAt.IsZero() {
		start, end = m.startAt, m.endAt
	}
	if item.kind == driveStart {
		if start.IsZero() {
			start = item.occurredAt
		}
		if item.ratedRangeKM != nil {
			details += fmt.Sprintf("\n表显续航：%.1f km", *item.ratedRangeKM)
		}
	} else if end.IsZero() {
		end = item.occurredAt
	}
	legs, distance, levels := route.energyLegs(style.lowWhKM, style.highWhKM)
	if item.kind == driveEnd && !route.ended.IsZero() {
		card.Header.Template = "green"
		details += " · 记录 " + durationLabel(route.ended.Sub(route.started))
		if len(legs) > 0 {
			details += fmt.Sprintf("  ·  GPS 里程约 %.2f km", distance)
		} else if route.first != nil {
			details += "\nGPS 轨迹点不足"
		}
		if route.partial {
			details += "\n仅包含服务上线后收到的行程数据"
		}
		if route.gaps > 0 {
			details += "\n轨迹存在定位间断，里程只计算已记录路段"
		}
	}
	card.Elements = append(card.Elements, cardElement{Tag: "div", Text: plain(details)})
	if item.kind == driveEnd && !start.IsZero() && !end.IsZero() {
		card.Elements = append(card.Elements, cardNote(cardPeriod(start, end, item.zone)))
	} else if item.kind == driveStart {
		appendEventTime(&card, "开始时间", start, item.zone)
		if item.battery != nil {
			card.Elements = append(card.Elements, chargeBar(item.battery, nil))
		}
		if item.navigation != nil {
			appendNavigation(&card, item.navigation)
		}
	} else {
		appendEventTime(&card, "结束时间", end, item.zone)
	}
	if item.kind == driveEnd {
		var metrics tripMetrics
		metrics.end.ratedRangeKM = item.ratedRangeKM
		if m != nil {
			metrics = *m
		}
		card.Elements = append(card.Elements, tripMetricRows(metrics, route, distance)...)
		card.Elements = append(card.Elements, route.insightElements()...)
	}
	var placeNames <-chan [2]string
	if style.amap != nil && route.first != nil && !requireImage {
		last := route.last
		if last == route.first {
			last = nil
		}
		placeNames = startTripPlaceLookup(ctx, style.amap, route.first, last, "", "")
	}

	var imageKey, note string
	switch {
	case route.first == nil:
		note = "暂未收到车辆定位"
	case style.private:
		note = "隐私保护中，已隐藏静态地图和精确地点"
	case f.images == nil:
		note = "地图图片需要配置飞书应用的图片上传权限"
	default:
		var err error
		imageKey, note, err = f.images.uploadRoute(ctx, *route, legs, levels, style)
		if err != nil {
			if requireImage {
				return feishuCard{}, err
			}
			log.Printf("map delivery unavailable for car %d (%s): %v", item.carID, item.kind, err)
			note = "地图图片暂时无法上传"
		}
	}
	if requireImage && imageKey == "" {
		return feishuCard{}, fmt.Errorf("no Feishu image key for sample trip")
	}
	var names [2]string
	if placeNames != nil {
		names = <-placeNames
		places := "A 起点 · " + names[0]
		if item.kind == driveEnd {
			places += "\nB 终点 · " + names[1]
		}
		card.Elements = append([]cardElement{{Tag: "div", Text: plain(places)}}, card.Elements...)
	}
	if imageKey != "" {
		alt := "行程起点地图"
		if item.kind == driveEnd {
			alt = "按时段净能耗分色的行程地图"
		}
		card.Elements = append(card.Elements, cardElement{Tag: "img", Image: imageKey, Alt: plain(alt), Mode: "fit_horizontal", Preview: true})
		if item.kind == driveEnd && len(legs) != 0 {
			card.Elements = append(card.Elements, cardNote(routeEnergyLegend))
		}
	}
	if note != "" {
		card.Elements = append(card.Elements, cardElement{Tag: "div", Text: plain(note)})
	}
	if buttons := routeMapButtons(route, legs, levels, names, style); len(buttons) > 0 {
		if item.kind == driveEnd && buttons[0].Text.Content == "打开交互地图" && len(route.series) > 1 {
			link := buttons[0].URL
			extra := []cardElement{{Tag: "button", Text: plain("行程详情"), URL: link + "#details", Type: "default"}, {Tag: "button", Text: plain("轨迹回放"), URL: link + "#play", Type: "default"}}
			if route.comparison != "" {
				extra = append(extra, cardElement{Tag: "button", Text: plain("路线对比"), URL: link + "#compare", Type: "default"})
			}
			card.Elements = append(card.Elements, cardElement{Tag: "action", Actions: extra})
		}
		card.Elements = append(card.Elements, cardElement{Tag: "action", Actions: buttons})
	}
	return card, nil
}

func (f *feishuImages) uploadRoute(ctx context.Context, route tripMap, legs []energyLeg, levels []energyLevel, style mapStyle) (key, attribution string, err error) {
	image, attribution, err := renderRoute(ctx, route, legs, levels, style)
	if err != nil {
		return "", "", err
	}
	if len(image) == 0 {
		return "", "", fmt.Errorf("route has no GPS points")
	}
	key, err = f.upload(ctx, image)
	if err != nil {
		return "", "", err
	}
	if attribution == "" {
		attribution = "GPS 轨迹示意图"
		if style.amap != nil || style.tileURL != "" {
			attribution = "道路底图暂不可用 · " + attribution
		}
	}
	return key, attribution, nil
}

const routeEnergyLegend = "A 起点 · B 终点 · 灰色表示能耗数据不足"

func routeMapButtons(route *tripMap, legs []energyLeg, levels []energyLevel, names [2]string, style mapStyle) []cardElement {
	var buttons []cardElement
	if link, ok := style.pages.button(route, legs, levels, names, style); ok {
		buttons = append(buttons, link)
	}
	if style.private {
		return buttons
	}
	first, last := route.first, route.last
	if first == last {
		last = nil
	}
	for _, point := range []struct {
		label string
		fix   *gpsFix
	}{{"查看起点", first}, {"查看终点", last}} {
		if point.fix == nil {
			continue
		}
		p := point.fix.point
		link := fmt.Sprintf("https://www.openstreetmap.org/?mlat=%.6f&mlon=%.6f#map=16/%.6f/%.6f", p.lat, p.lon, p.lat, p.lon)
		if style.amap != nil && gcj02(p) != p {
			params := url.Values{"position": {mapLocation(p)}, "coordinate": {"wgs84"}, "name": {point.label}, "src": {"teslamate-message-push"}}
			link = "https://uri.amap.com/marker?" + params.Encode()
		}
		buttons = append(buttons, cardElement{
			Tag: "button", Type: "default", Text: plain(point.label),
			URL: link,
		})
	}
	return buttons
}

func sampleTripEvent(now time.Time, style mapStyle) event {
	route := &tripMap{started: now.Add(-10 * time.Minute), ended: now}
	var origin coordinate
	if style.amap != nil || style.tileURL != "" {
		origin = coordinate{lat: 31.226, lon: 121.468}
	}
	previous := gpsFix{origin, route.started}
	route.series = append(route.series, tripPoint{At: previous.at.UnixMilli(), Point: browserPoint(previous.point)})
	for step := 1; step <= 10; step++ {
		next := gpsFix{coordinate{origin.lat + float64(step%3)*0.001, origin.lon + float64(step)*0.002}, route.started.Add(time.Duration(step) * time.Minute)}
		km := distanceKM(previous.point, next.point)
		rate := style.lowWhKM * 0.7
		if step <= 3 {
			rate = style.highWhKM * 1.2
		}
		route.legs = append(route.legs, tripLeg{previous, next, km, km * rate, 60})
		speed, kw := km*60, km*rate*.06
		route.series = append(route.series, tripPoint{At: next.at.UnixMilli(), Point: browserPoint(next.point), Speed: &speed, Power: &kw})
		previous = next
	}
	route.first = &route.legs[0].from
	route.last = &route.legs[len(route.legs)-1].to
	from, to := 80, 77
	startRange, endRange, average, peak := 420.0, 404.5, 42.8, 63.0
	metrics := &tripMetrics{
		start:        tripReadings{battery: &from, ratedRangeKM: &startRange},
		end:          tripReadings{battery: &to, ratedRangeKM: &endRange},
		averageSpeed: &average, maxSpeed: &peak,
	}
	return event{kind: driveEnd, carName: "演示车辆 · 模拟路线", route: route, tripMetrics: metrics}
}
