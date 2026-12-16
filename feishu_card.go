package main

import (
	"fmt"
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
	Value           map[string]string `json:"value,omitempty"`
	Tag             string            `json:"tag"`
	Text            *cardText         `json:"text,omitempty"`
	Alt             *cardText         `json:"alt,omitempty"`
	Image           string            `json:"img_key,omitempty"`
	Mode            string            `json:"mode,omitempty"`
	Preview         bool              `json:"preview,omitempty"`
	Actions         []cardElement     `json:"actions,omitempty"`
	URL             string            `json:"url,omitempty"`
	Type            string            `json:"type,omitempty"`
	Content         string            `json:"content,omitempty"`
	Columns         []cardColumn      `json:"columns,omitempty"`
	FlexMode        string            `json:"flex_mode,omitempty"`
	BackgroundStyle string            `json:"background_style,omitempty"`
	Notes           []cardText        `json:"elements,omitempty"`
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

func newTeslaMateCard(title, palette string) feishuCard {
	return feishuCard{Header: cardHeader{Title: *plain("TeslaMate · " + title), Template: palette}}
}

func metricText(label, value, detail string) cardElement {
	content := "<font color='grey'>" + label + "</font>\n**" + value + "**"
	if detail != "" {
		content += "\n" + detail
	}
	return cardElement{Tag: "markdown", Content: content}
}

func metricColumn(label, value, detail string) cardColumn {
	return cardColumn{Tag: "column", Width: "weighted", Weight: 1, Elements: []cardElement{metricText(label, value, detail)}}
}

func metricRow(left, right cardColumn) cardElement {
	return cardElement{Tag: "column_set", FlexMode: "bisect", BackgroundStyle: "grey", Columns: []cardColumn{left, right}}
}

func cardNote(text string) cardElement {
	return cardElement{Tag: "note", Notes: []cardText{*plain(text)}}
}

func formatDurationMinutes(minutes int) string {
	if minutes >= 60 {
		return fmt.Sprintf("%d 小时 %d 分", minutes/60, minutes%60)
	}
	return fmt.Sprintf("%d 分钟", minutes)
}

func durationLabel(d time.Duration) string {
	if d < time.Minute {
		return fmt.Sprintf("%d 秒", max(1, int(d.Round(time.Second)/time.Second)))
	}
	return formatDurationMinutes(int(d.Round(time.Minute) / time.Minute))
}

func cardPeriod(start, end time.Time, zone *time.Location) string {
	if zone == nil {
		zone = time.Local
	}
	start, end = start.In(zone), end.In(zone)
	const full = "2006-01-02 15:04:05"
	layout := full
	if midnight(start).Equal(midnight(end)) {
		layout = "15:04:05"
	}
	return start.Format(full) + " → " + end.Format(layout)
}

func chargeBar(battery, target *int) cardElement {
	filled := *battery / 10
	line := "<font color='green'>" + strings.Repeat("▰", filled) + "</font><font color='grey'>" + strings.Repeat("▱", 10-filled) + "</font>"
	line += fmt.Sprintf("　**%d%%**", *battery)
	if target != nil {
		line += fmt.Sprintf(" / 目标 %d%%", *target)
	}
	return cardElement{Tag: "markdown", Content: line}
}
