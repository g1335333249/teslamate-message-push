package main

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	_ "image/jpeg"
	"image/png"
	"io"
	"math"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/image/font"
	"golang.org/x/image/font/basicfont"
	"golang.org/x/image/math/fixed"
)

const (
	mapWidth  = 960
	mapHeight = 500
	tileSize  = 256
)

var (
	mapInk     = color.RGBA{26, 42, 55, 255}
	mapWhite   = color.RGBA{255, 255, 255, 255}
	mapBlue    = color.RGBA{32, 96, 174, 255}
	mapGrid    = color.RGBA{221, 230, 235, 255}
	bandColors = [...]color.RGBA{
		{115, 128, 139, 255}, {17, 145, 93, 255}, {213, 133, 15, 255}, {213, 55, 64, 255},
	}
)

type mapStyle struct {
	tileURL, attribution string
	lowWhKM, highWhKM    float64
}

type mapViewport struct {
	x, y, world, anchor float64
	zoom                int
}

func mercator(p coordinate) (x, y float64) {
	lat := math.Max(-85.05112878, math.Min(85.05112878, p.lat)) * math.Pi / 180
	return (p.lon + 180) / 360, (1 - math.Asinh(math.Tan(lat))/math.Pi) / 2
}

func viewport(route tripMap) mapViewport {
	anchor, y := mercator(route.first.point)
	minX, minY, maxX, maxY := anchor, y, anchor, y
	extend := func(p coordinate) {
		x, y := mercator(p)
		x -= math.Round(x - anchor)
		minX, minY = min(minX, x), min(minY, y)
		maxX, maxY = max(maxX, x), max(maxY, y)
	}
	for _, leg := range route.legs {
		extend(leg.from.point)
		extend(leg.to.point)
	}
	if route.last != nil {
		extend(route.last.point)
	}
	for z := 16; z >= 0; z-- {
		world := math.Ldexp(tileSize, z)
		if (maxX-minX)*world <= mapWidth-160 && (maxY-minY)*world <= mapHeight-150 {
			return mapViewport{(minX+maxX)*world/2 - mapWidth/2, (minY+maxY)*world/2 - mapHeight/2, world, anchor, z}
		}
	}
	panic("valid coordinates must fit at zoom zero")
}

func (v mapViewport) pixel(p coordinate) image.Point {
	x, y := mercator(p)
	x -= math.Round(x - v.anchor)
	return image.Pt(int(math.Round(x*v.world-v.x)), int(math.Round(y*v.world-v.y)))
}

func renderRoute(ctx context.Context, route tripMap, legs []energyLeg, style mapStyle) ([]byte, bool, error) {
	if route.first == nil {
		return nil, false, nil
	}
	view := viewport(route)
	img := image.NewRGBA(image.Rect(0, 0, mapWidth, mapHeight))
	draw.Draw(img, img.Bounds(), image.NewUniform(color.RGBA{242, 247, 249, 255}), image.Point{}, draw.Src)
	for x := 0; x < mapWidth; x += 64 {
		draw.Draw(img, image.Rect(x, 0, x+1, mapHeight), image.NewUniform(mapGrid), image.Point{}, draw.Src)
	}
	for y := 0; y < mapHeight; y += 64 {
		draw.Draw(img, image.Rect(0, y, mapWidth, y+1), image.NewUniform(mapGrid), image.Point{}, draw.Src)
	}
	hasTiles := false
	if style.tileURL != "" {
		hasTiles = drawTiles(ctx, img, view, style.tileURL)
	}
	for _, leg := range legs {
		paintLine(img, view.pixel(leg.from.point), view.pixel(leg.to.point), 7, mapWhite)
	}
	for _, leg := range legs {
		paintLine(img, view.pixel(leg.from.point), view.pixel(leg.to.point), 4, bandColors[leg.band])
	}

	start := view.pixel(route.first.point)
	last := start
	if route.last != nil {
		last = view.pixel(route.last.point)
	}
	if route.ended.IsZero() || route.last == route.first {
		paintMarker(img, start, "A", mapBlue)
	} else if start.Sub(last).In(image.Rect(-15, -15, 16, 16)) {
		paintMarker(img, start, "A/B", mapInk)
	} else {
		paintMarker(img, start, "A", mapBlue)
		paintMarker(img, last, "B", mapInk)
	}

	const scaleX, scaleY = 22, mapHeight - 22
	metersPerPixel := 40075017 * math.Cos(route.first.point.lat*math.Pi/180) / view.world
	if metersPerPixel > 0.001 {
		approxMeters := metersPerPixel * 100
		base := math.Pow(10, math.Floor(math.Log10(approxMeters)))
		meters := base
		for _, multiplier := range []float64{2, 5} {
			if base*multiplier <= approxMeters {
				meters = base * multiplier
			}
		}
		xEnd := scaleX + int(meters/metersPerPixel)
		draw.Draw(img, image.Rect(scaleX-7, scaleY-23, xEnd+10, scaleY+7), image.NewUniform(mapWhite), image.Point{}, draw.Src)
		paintLine(img, image.Pt(scaleX, scaleY), image.Pt(xEnd, scaleY), 1, mapInk)
		label := fmt.Sprintf("%.0f m", meters)
		if meters >= 1000 {
			label = fmt.Sprintf("%g km", meters/1000)
		}
		printMapText(img, scaleX, scaleY-5, label, mapInk)
	}
	if hasTiles {
		draw.Draw(img, image.Rect(0, 0, mapWidth, 23), image.NewUniform(mapWhite), image.Point{}, draw.Src)
		printMapText(img, 14, 16, style.attribution, mapInk)
	}
	var pngData bytes.Buffer
	err := png.Encode(&pngData, img)
	return pngData.Bytes(), hasTiles, err
}

func paintMarker(img *image.RGBA, at image.Point, label string, c color.RGBA) {
	paintDisk(img, at, 19, mapWhite)
	paintDisk(img, at, 15, c)
	printMapText(img, at.X-len(label)*7/2, at.Y+4, label, mapWhite)
}

func printMapText(img draw.Image, x, y int, text string, c color.Color) {
	d := font.Drawer{Dst: img, Src: image.NewUniform(c), Face: basicfont.Face7x13, Dot: fixed.P(x, y)}
	d.DrawString(text)
}

func paintDisk(img *image.RGBA, at image.Point, radius int, c color.RGBA) {
	for y := -radius; y <= radius; y++ {
		for x := -radius; x <= radius; x++ {
			if x*x+y*y <= radius*radius {
				img.SetRGBA(at.X+x, at.Y+y, c)
			}
		}
	}
}

func paintLine(img *image.RGBA, a, b image.Point, radius int, c color.RGBA) {
	delta := b.Sub(a)
	steps := max(1, int(math.Ceil(math.Hypot(float64(delta.X), float64(delta.Y)))))
	for step := 0; step <= steps; step++ {
		p := a.Add(image.Pt(delta.X*step/steps, delta.Y*step/steps))
		paintDisk(img, p, radius, c)
	}
}

func drawTiles(ctx context.Context, dst draw.Image, v mapViewport, pattern string) bool {
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	type fetched struct {
		bounds image.Rectangle
		img    image.Image
	}
	tiles := make(chan fetched, 20)
	var workers sync.WaitGroup
	firstX, firstY := int(math.Floor(v.x/tileSize)), int(math.Floor(v.y/tileSize))
	lastX, lastY := int(math.Floor((v.x+mapWidth-1)/tileSize)), int(math.Floor((v.y+mapHeight-1)/tileSize))
	count := 1 << v.zoom
	for y := max(0, firstY); y <= min(lastY, count-1); y++ {
		for x := firstX; x <= lastX; x++ {
			workers.Add(1)
			go func() {
				defer workers.Done()
				tileX := ((x % count) + count) % count
				tileURL := strings.NewReplacer("{z}", strconv.Itoa(v.zoom), "{x}", strconv.Itoa(tileX), "{y}", strconv.Itoa(y)).Replace(pattern)
				if img := fetchTile(ctx, tileURL); img != nil {
					left, top := x*tileSize-int(math.Floor(v.x)), y*tileSize-int(math.Floor(v.y))
					tiles <- fetched{image.Rect(left, top, left+tileSize, top+tileSize), img}
				}
			}()
		}
	}
	go func() { workers.Wait(); close(tiles) }()
	drawn := false
	for tile := range tiles {
		draw.Draw(dst, tile.bounds, tile.img, tile.img.Bounds().Min, draw.Over)
		drawn = true
	}
	return drawn
}

func fetchTile(ctx context.Context, location string) image.Image {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, location, nil)
	if err != nil {
		return nil
	}
	req.Header.Set("User-Agent", "TeslaMate-Message-Push route renderer")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil
	}
	data, err := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	if err != nil {
		return nil
	}
	config, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || config.Width != tileSize || config.Height != tileSize {
		return nil
	}
	img, _, _ := image.Decode(bytes.NewReader(data))
	return img
}
