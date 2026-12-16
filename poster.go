package main

import (
	"bytes"
	"context"
	"database/sql"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"time"

	scale "golang.org/x/image/draw"
)

func posterPNG(w reportWindow, rows []vehicleUsage, samples map[int][]driveSample) ([]byte, error) {
	img := image.NewRGBA(image.Rect(0, 0, 1080, 560))
	mint, white, muted := color.RGBA{94, 240, 201, 255}, color.RGBA{245, 252, 255, 255}, color.RGBA{155, 193, 210, 255}
	fill := func(x, y, w, h int, c color.RGBA) {
		draw.Draw(img, image.Rect(x, y, x+w, y+h), image.NewUniform(c), image.Point{}, draw.Src)
	}
	for y := range 560 {
		fill(0, y, 1080, 1, color.RGBA{11, byte(35 + y/22), byte(58 + y/28), 255})
	}
	label := func(x, y, n int, text string, col color.RGBA) {
		src := image.NewRGBA(image.Rect(0, 0, 7*len(text), 14))
		printMapText(src, 0, 11, text, col)
		scale.NearestNeighbor.Scale(img, image.Rect(x, y, x+src.Rect.Dx()*n, y+14*n), src, src.Bounds(), draw.Over, nil)
	}
	var trips int
	var km, hours float64
	for _, row := range rows {
		trips += row.drives
		km += row.distanceKM
		hours += row.drivingSeconds / 3600
	}
	title, period := "MONTH IN REVIEW", w.start.Format("2006 / 01")
	if w.kind == yearly {
		title, period = "YEAR IN REVIEW", w.start.Format("2006")
	}
	label(52, 42, 2, "TESLAMATE    /    "+title, mint)
	label(880, 42, 2, period, white)
	label(52, 108, 6, fmt.Sprintf("%.1f km", km), white)
	label(54, 216, 2, fmt.Sprintf("%d TRIPS     /     %.1f HOURS     /     %d CARS", trips, hours, len(rows)), muted)
	var bars []float64
	var peak float64
	var best string
	for t := w.start; t.Before(w.end); {
		end := t.AddDate(0, 0, 1)
		layout := "01/02"
		if w.kind == yearly {
			end = t.AddDate(0, 1, 0)
			layout = "Jan"
		}
		var sum driveTotals
		for _, list := range samples {
			for _, d := range list {
				sum.add(d, t, end)
			}
		}
		if sum.km > peak {
			best, peak = t.Format(layout), sum.km
		}
		bars = append(bars, sum.km)
		t = end
	}
	if peak > 0 {
		label(54, 290, 2, fmt.Sprintf("PEAK DISTANCE    %s    %.1f km", best, peak), mint)
		for i, km := range bars {
			step := 974 / len(bars)
			h := max(3, int(145*km/peak))
			col := color.RGBA{46, 154, 160, 255}
			if km == peak {
				col = mint
			}
			fill(54+i*step, 501-h, step-8, h, col)
		}
	}
	var out bytes.Buffer
	err := png.Encode(&out, img)
	return out.Bytes(), err
}

func appendPoster(ctx context.Context, card *feishuCard, app *feishuImages, db *sql.DB, c config, w reportWindow, rows []vehicleUsage) {
	if app == nil || len(rows) == 0 || !(w.kind == monthly && c.on("poster") || w.kind == yearly && c.on("memory")) {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	samples, err := readSamples(ctx, db, w, c.carIDs, false, false)
	if err != nil {
		return
	}
	data, err := posterPNG(w, rows, samples)
	if err != nil {
		return
	}
	client := feishuImages{id: app.id, secret: app.secret, client: app.client, baseURL: app.baseURL}
	key, err := client.upload(ctx, data)
	if err != nil {
		return
	}
	card.Elements = append([]cardElement{{Tag: "img", Alt: plain("行驶里程与高峰回顾"), Image: key, Mode: "fit_horizontal", Preview: true}}, card.Elements...)
}
