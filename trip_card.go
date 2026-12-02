package main

import (
	"context"
	"fmt"
	"log"
	"time"
)

func (f feishu) sendTrip(ctx context.Context, item event, style mapStyle, requireImage bool) error {
	card := newTeslaMateCard(eventTitles[item.kind], "blue")
	details := "车辆：" + item.vehicleName()
	if item.battery != nil {
		details += fmt.Sprintf("\n最近一次上报电量：%d%%", *item.battery)
	}
	route := item.route
	if route == nil {
		route = &tripMap{}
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
	if buttons := routeMapButtons(route.first, route.last); len(buttons) > 0 {
		card.Elements = append(card.Elements, cardElement{Tag: "action", Actions: buttons})
	}
	return f.sendCard(ctx, card)
}

func (f *feishuImages) uploadRoute(ctx context.Context, route tripMap, legs []energyLeg, style mapStyle) (key, attribution string, err error) {
	image, hasTiles, err := renderRoute(ctx, route, legs, style)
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
	if hasTiles {
		return key, style.attribution, nil
	}
	return key, "GPS 轨迹示意图", nil
}

func routeEnergyLegend(style mapStyle) string {
	return fmt.Sprintf("A 起点  ·  B 终点\n🟢 低 < %g  ·  🟠 中 %g–%g  ·  🔴 高 ≥ %g Wh/km  ·  灰色 数据不足",
		style.lowWhKM, style.lowWhKM, style.highWhKM, style.highWhKM)
}

func routeMapButtons(first, last *gpsFix) []cardElement {
	var buttons []cardElement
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
		buttons = append(buttons, cardElement{
			Tag: "button", Type: "default", Text: plain(point.label),
			URL: fmt.Sprintf("https://www.openstreetmap.org/?mlat=%.6f&mlon=%.6f#map=16/%.6f/%.6f", p.lat, p.lon, p.lat, p.lon),
		})
	}
	return buttons
}

func sampleTripEvent(now time.Time, style mapStyle) event {
	route := &tripMap{started: now.Add(-10 * time.Minute), ended: now}
	previous := gpsFix{coordinate{0, 0}, route.started}
	for step := 1; step <= 10; step++ {
		next := gpsFix{coordinate{float64(step%3) * 0.001, float64(step) * 0.002}, route.started.Add(time.Duration(step) * time.Minute)}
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
	return event{kind: driveEnd, carName: "演示车辆 · 模拟路线", route: route}
}
