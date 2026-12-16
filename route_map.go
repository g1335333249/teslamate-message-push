package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	_ "image/jpeg"
	"image/png"
	"io"
	"log"
	"math"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	xdraw "golang.org/x/image/draw"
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
	mapInk   = color.RGBA{26, 42, 55, 255}
	mapWhite = color.RGBA{255, 255, 255, 255}
	mapBlue  = color.RGBA{32, 96, 174, 255}
	mapGrid  = color.RGBA{221, 230, 235, 255}
)

type mapStyle struct {
	private              bool
	tileURL, attribution string
	lowWhKM, highWhKM    float64
	tileMaxZoom          int
	amap                 *amapClient
	pages                *tripMapPages
}

type mapViewport struct {
	x, y, world, anchor float64
	zoom                int
	project             func(coordinate) (float64, float64)
}

func mercator(p coordinate) (x, y float64) {
	lat := math.Max(-85.05112878, math.Min(85.05112878, p.lat)) * math.Pi / 180
	return (p.lon + 180) / 360, (1 - math.Asinh(math.Tan(lat))/math.Pi) / 2
}

func viewport(route tripMap, project func(coordinate) (float64, float64), maxZoom int) mapViewport {
	anchor, y := project(route.first.point)
	minX, minY, maxX, maxY := anchor, y, anchor, y
	extend := func(p coordinate) {
		x, y := project(p)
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
	world := math.Ldexp(tileSize, maxZoom)
	if maxX == minX && maxY == minY {
		world = math.Ldexp(tileSize, 18)
	}
	if extent := maxX - minX; extent > 0 {
		world = min(world, (mapWidth-144)/extent)
	}
	if extent := maxY - minY; extent > 0 {
		world = min(world, (mapHeight-144)/extent)
	}
	return mapViewport{
		x:     (minX+maxX)*world/2 - mapWidth/2,
		y:     (minY+maxY)*world/2 - mapHeight/2,
		world: world, anchor: anchor, zoom: int(math.Floor(math.Log2(world / tileSize))), project: project,
	}
}

func (v mapViewport) center() coordinate {
	x := (v.x + mapWidth/2) / v.world
	y := (v.y + mapHeight/2) / v.world
	return coordinate{
		lat: math.Atan(math.Sinh(math.Pi*(1-2*y))) * 180 / math.Pi,
		lon: (x-math.Floor(x))*360 - 180,
	}
}

func (v mapViewport) pixel(p coordinate) image.Point {
	x, y := v.project(p)
	x -= math.Round(x - v.anchor)
	return image.Pt(int(math.Round(x*v.world-v.x)), int(math.Round(y*v.world-v.y)))
}

func renderRoute(ctx context.Context, route tripMap, legs []energyLeg, levels []energyLevel, style mapStyle) ([]byte, string, error) {
	if route.first == nil {
		return nil, "", nil
	}
	view := viewport(route, mercator, 21)
	img := image.NewRGBA(image.Rect(0, 0, mapWidth, mapHeight))
	draw.Draw(img, img.Bounds(), image.NewUniform(color.RGBA{242, 247, 249, 255}), image.Point{}, draw.Src)
	var attribution string
	if style.amap != nil && gcj02(route.first.point) != route.first.point && (route.last == nil || gcj02(route.last.point) != route.last.point) {
		amapView := viewport(route, amapProjection, 20)
		base, rect, err := style.amap.staticMap(ctx, amapView)
		if err != nil && !errors.Is(err, context.Canceled) {
			log.Printf("Amap road map unavailable: %v", err)
		} else if err == nil {
			xdraw.BiLinear.Scale(img, rect, base, base.Bounds(), draw.Src, nil)
			view, attribution = amapView, "高德地图"
		}
	}
	if attribution == "" && style.tileURL != "" {
		if drawTiles(ctx, img, view, style) {
			attribution = style.attribution
			draw.Draw(img, image.Rect(0, 0, mapWidth, 23), image.NewUniform(mapWhite), image.Point{}, draw.Src)
			printMapText(img, 14, 16, attribution, mapInk)
		}
	}
	if attribution == "" {
		for x := 0; x < mapWidth; x += 64 {
			draw.Draw(img, image.Rect(x, 0, x+1, mapHeight), image.NewUniform(mapGrid), image.Point{}, draw.Src)
		}
		for y := 0; y < mapHeight; y += 64 {
			draw.Draw(img, image.Rect(0, y, mapWidth, y+1), image.NewUniform(mapGrid), image.Point{}, draw.Src)
		}
	}
	for _, leg := range legs {
		paintLine(img, view.pixel(leg.from.point), view.pixel(leg.to.point), 7, mapWhite)
	}
	for _, leg := range legs {
		paintLine(img, view.pixel(leg.from.point), view.pixel(leg.to.point), 4, levels[leg.band].shade)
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

	// Leave the bottom edge of a provider's map clear for its own attribution.
	const scaleX, scaleY = 22, 46
	metersPerPixel := 40075017 * math.Cos(view.center().lat*math.Pi/180) / view.world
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
		label := fmt.Sprintf("%g m", meters)
		if meters >= 1000 {
			label = fmt.Sprintf("%g km", meters/1000)
		}
		printMapText(img, scaleX, scaleY-5, label, mapInk)
	}
	var pngData bytes.Buffer
	if len(legs) > 0 {
		img = drawEnergyLegend(img, levels)
	}
	err := png.Encode(&pngData, img)
	return pngData.Bytes(), attribution, err
}

func drawEnergyLegend(img *image.RGBA, levels []energyLevel) *image.RGBA {
	const columns, rowHeight = 8, 24
	labels := append(append([]energyLevel(nil), levels[1:]...), levels[0])
	rows := (len(labels) + columns - 1) / columns
	out := image.NewRGBA(image.Rect(0, 0, mapWidth, mapHeight+rowHeight*(rows+1)))
	draw.Draw(out, out.Bounds(), image.NewUniform(mapWhite), image.Point{}, draw.Src)
	draw.Draw(out, img.Bounds(), img, image.Point{}, draw.Src)
	printMapText(out, 16, mapHeight+16, "Wh/km", mapInk)
	for i, level := range labels {
		x, y := 16+(i%columns)*118, mapHeight+rowHeight*(i/columns+1)
		draw.Draw(out, image.Rect(x, y+6, x+14, y+13), image.NewUniform(level.shade), image.Point{}, draw.Src)
		label := strings.NewReplacer("–", "-", "≤", "<=", "数据不足", "N/A").Replace(level.Label)
		printMapText(out, x+20, y+14, label, mapInk)
	}
	return out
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

func drawTiles(ctx context.Context, dst draw.Image, v mapViewport, style mapStyle) bool {
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	zoom := min(v.zoom, style.tileMaxZoom)
	if style.tileMaxZoom == 0 {
		zoom = min(v.zoom, 19)
	}
	if drawTilesAtZoom(ctx, dst, v, style.tileURL, zoom) {
		return true
	}
	// Existing servers that stop at the previous zoom limit can still serve
	// a road layer for a short route. Overzoom those tiles at the same scale.
	return zoom > 16 && ctx.Err() == nil && drawTilesAtZoom(ctx, dst, v, style.tileURL, 16)
}

func drawTilesAtZoom(ctx context.Context, dst draw.Image, v mapViewport, pattern string, zoom int) bool {
	type fetched struct {
		bounds image.Rectangle
		img    image.Image
	}
	tiles := make(chan fetched, 20)
	var workers sync.WaitGroup
	scaledTile := v.world / math.Ldexp(1, zoom)
	firstX, firstY := int(math.Floor(v.x/scaledTile)), int(math.Floor(v.y/scaledTile))
	lastX, lastY := int(math.Floor((v.x+mapWidth-1)/scaledTile)), int(math.Floor((v.y+mapHeight-1)/scaledTile))
	count := 1 << zoom
	for y := max(0, firstY); y <= min(lastY, count-1); y++ {
		for x := firstX; x <= lastX; x++ {
			workers.Add(1)
			go func() {
				defer workers.Done()
				tileX := ((x % count) + count) % count
				tileURL := strings.NewReplacer("{z}", strconv.Itoa(zoom), "{x}", strconv.Itoa(tileX), "{y}", strconv.Itoa(y)).Replace(pattern)
				if img := fetchTile(ctx, tileURL); img != nil {
					rect := image.Rect(int(math.Round(float64(x)*scaledTile-v.x)), int(math.Round(float64(y)*scaledTile-v.y)),
						int(math.Round(float64(x+1)*scaledTile-v.x)), int(math.Round(float64(y+1)*scaledTile-v.y)))
					tiles <- fetched{rect, img}
				}
			}()
		}
	}
	go func() { workers.Wait(); close(tiles) }()
	drawn := false
	for tile := range tiles {
		xdraw.BiLinear.Scale(dst, tile.bounds, tile.img, tile.img.Bounds(), draw.Over, nil)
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
