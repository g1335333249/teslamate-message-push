package main

import (
	"context"
	"fmt"
	"log"
	"net/url"
	"time"
)

func (f feishu) sendTrip(ctx context.Context, item event, style mapStyle, requireImage bool) error {
	card := newTeslaMateCard(eventTitles[item.kind], "blue")
	details := "车辆：" + item.vehicleName()
	m := item.tripMetrics
	if item.battery != nil && (m == nil || m.start.battery == nil || m.end.battery == nil) {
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
	legs, distance := route.energyLegs(style.lowWhKM, style.highWhKM)
	if item.kind == driveEnd && !route.ended.IsZero() {
		card.Header.Template = "green"
		details += fmt.Sprintf("\n记录时长：%s", route.ended.Sub(route.started).Round(time.Second))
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
	appendEventTime(&card, "开始时间", start, item.zone)
	if item.kind == driveEnd {
		appendEventTime(&card, "结束时间", end, item.zone)
		var metrics tripMetrics
		metrics.end.ratedRangeKM = item.ratedRangeKM
		if m != nil {
			metrics = *m
		}
		card.Elements = append(card.Elements, tripMetricRows(metrics, route, distance)...)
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
	case f.images == nil:
		note = "地图图片需要配置飞书应用的图片上传权限"
	default:
		var err error
		imageKey, note, err = f.images.uploadRoute(ctx, *route, legs, style)
		if err != nil {
			if requireImage {
				return err
			}
			log.Printf("map delivery unavailable for car %d (%s): %v", item.carID, item.kind, err)
			note = "地图图片暂时无法上传"
		}
	}
	if requireImage && imageKey == "" {
		return fmt.Errorf("no Feishu image key for sample trip")
	}
	var names [2]string
	if placeNames != nil {
		names = <-placeNames
		places := "A 起点 · " + names[0]
		if item.kind == driveEnd {
			places += "\nB 终点 · " + names[1]
		}
		card.Elements = append(card.Elements, cardElement{Tag: "div", Text: plain(places)})
	}
	if imageKey != "" {
		alt := "行程起点地图"
		if item.kind == driveEnd {
			alt = "按时段净能耗分色的行程地图"
		}
		card.Elements = append(card.Elements, cardElement{Tag: "img", Image: imageKey, Alt: plain(alt), Mode: "fit_horizontal", Preview: true})
		if item.kind == driveEnd && len(legs) != 0 {
			card.Elements = append(card.Elements, cardElement{Tag: "div", Text: plain(routeEnergyLegend(style))})
		}
	}
	if note != "" {
		card.Elements = append(card.Elements, cardElement{Tag: "div", Text: plain(note)})
	}
	if buttons := routeMapButtons(route, legs, names, style); len(buttons) > 0 {
		card.Elements = append(card.Elements, cardElement{Tag: "action", Actions: buttons})
	}
	return f.sendCard(ctx, card)
}

func (f *feishuImages) uploadRoute(ctx context.Context, route tripMap, legs []energyLeg, style mapStyle) (key, attribution string, err error) {
	image, attribution, err := renderRoute(ctx, route, legs, style)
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

func routeEnergyLegend(style mapStyle) string {
	return fmt.Sprintf("A 起点  ·  B 终点\n🟢 低 < %g  ·  🟠 中 %g–%g  ·  🔴 高 ≥ %g Wh/km  ·  灰色 数据不足",
		style.lowWhKM, style.lowWhKM, style.highWhKM, style.highWhKM)
}

func routeMapButtons(route *tripMap, legs []energyLeg, names [2]string, style mapStyle) []cardElement {
	var buttons []cardElement
	if link, ok := style.pages.button(route, legs, names, style); ok {
		buttons = append(buttons, link)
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
	for step := 1; step <= 10; step++ {
		next := gpsFix{coordinate{origin.lat + float64(step%3)*0.001, origin.lon + float64(step)*0.002}, route.started.Add(time.Duration(step) * time.Minute)}
		km := distanceKM(previous.point, next.point)
		rate := style.lowWhKM * 0.7
		if step <= 3 {
			rate = style.highWhKM * 1.2
		}
		route.legs = append(route.legs, tripLeg{previous, next, km, km * rate, 60})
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
