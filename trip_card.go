package main

import (
	"context"
	"fmt"
	"log"
	"strings"
	"time"
)

type cardText struct {
	Tag     string `json:"tag"`
	Content string `json:"content"`
}

type cardHeader struct {
	Title    cardText `json:"title"`
	Template string   `json:"template"`
}

type cardElement struct {
	Tag             string        `json:"tag"`
	Text            *cardText     `json:"text,omitempty"`
	Alt             *cardText     `json:"alt,omitempty"`
	Image           string        `json:"img_key,omitempty"`
	Mode            string        `json:"mode,omitempty"`
	Preview         bool          `json:"preview,omitempty"`
	Actions         []cardElement `json:"actions,omitempty"`
	URL             string        `json:"url,omitempty"`
	Type            string        `json:"type,omitempty"`
	Content         string        `json:"content,omitempty"`
	Columns         []cardColumn  `json:"columns,omitempty"`
	FlexMode        string        `json:"flex_mode,omitempty"`
	BackgroundStyle string        `json:"background_style,omitempty"`
	Notes           []cardText    `json:"elements,omitempty"`
}

type cardColumn struct {
	Tag      string        `json:"tag"`
	Width    string        `json:"width"`
	Weight   int           `json:"weight"`
	Elements []cardElement `json:"elements"`
}

type feishuCard struct {
	Header   cardHeader    `json:"header"`
	Elements []cardElement `json:"elements"`
}

func plain(content string) *cardText {
	return &cardText{Tag: "plain_text", Content: content}
}

func (f feishu) sendEvent(ctx context.Context, item event, style mapStyle) error {
	if item.kind != driveStart && item.kind != driveEnd {
		return f.send(ctx, item.text())
	}
	return f.sendTrip(ctx, item, style, false)
}

func (f feishu) sendTrip(ctx context.Context, item event, style mapStyle, requireImage bool) error {
	title, details, _ := strings.Cut(item.text(), "\n")
	card := &feishuCard{Header: cardHeader{Title: *plain(title), Template: "blue"}}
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
		image, hasTiles, err := renderRoute(ctx, *route, legs, style)
		if err == nil {
			imageKey, err = f.images.upload(ctx, image)
		}
		if err != nil {
			if requireImage {
				return err
			}
			log.Printf("map delivery unavailable for car %d (%s): %v", item.carID, item.kind, err)
			note = "地图图片暂时无法上传"
		} else if hasTiles {
			note = style.attribution
		} else {
			note = "GPS 轨迹示意图"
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
			legend := fmt.Sprintf("A 起点  ·  B 终点\n🟢 低 < %g  ·  🟠 中 %g–%g  ·  🔴 高 ≥ %g Wh/km  ·  灰色 数据不足",
				style.lowWhKM, style.lowWhKM, style.highWhKM, style.highWhKM)
			card.Elements = append(card.Elements, cardElement{Tag: "div", Text: plain(legend)})
		}
	}
	if note != "" {
		card.Elements = append(card.Elements, cardElement{Tag: "div", Text: plain(note)})
	}
	var buttons []cardElement
	last := route.last
	if last == route.first {
		last = nil
	}
	for _, point := range []struct {
		label string
		fix   *gpsFix
	}{{"查看起点", route.first}, {"查看终点", last}} {
		if point.fix == nil {
			continue
		}
		p := point.fix.point
		buttons = append(buttons, cardElement{
			Tag: "button", Type: "default", Text: plain(point.label),
			URL: fmt.Sprintf("https://www.openstreetmap.org/?mlat=%.6f&mlon=%.6f#map=16/%.6f/%.6f", p.lat, p.lon, p.lat, p.lon),
		})
	}
	if len(buttons) > 0 {
		card.Elements = append(card.Elements, cardElement{Tag: "action", Actions: buttons})
	}
	return f.sendMessage(ctx, feishuMessage{Type: "interactive", Card: card})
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
