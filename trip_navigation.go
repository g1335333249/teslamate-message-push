package main

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"math"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/qichengzx/coordtransform"
)

const activeRouteTopic = "active_route"

type activeNavigation struct {
	name        string
	target      *coordinate
	km, minutes *float64
	arrival     *float64
}

func sameNavigationDestination(a, b *activeNavigation) bool {
	if a == nil || b == nil {
		return false
	}
	if a.name != "" && b.name != "" && a.name != b.name {
		return false
	}
	if a.target != nil && b.target != nil {
		return distanceKM(*a.target, *b.target) < 0.1
	}
	return a.name != "" && a.name == b.name
}

func parseActiveNavigation(value string) *activeNavigation {
	var sample struct {
		Name     string          `json:"destination"`
		Location json.RawMessage `json:"location"`
		Miles    *float64        `json:"miles_to_arrival"`
		Minutes  *float64        `json:"minutes_to_arrival"`
		Arrival  *float64        `json:"energy_at_arrival"`
		Error    string          `json:"error"`
	}
	if json.Unmarshal([]byte(value), &sample) != nil || sample.Error != "" {
		return nil
	}
	nav := &activeNavigation{name: strings.Join(strings.Fields(sample.Name), " ")}
	if target, ok := parseLocation(string(sample.Location)); ok {
		nav.target = &target
	}
	if nav.name == "" && nav.target == nil {
		return nil
	}
	if sample.Miles != nil && *sample.Miles >= 0 && *sample.Miles <= 30000 {
		km := *sample.Miles * 1.609344
		nav.km = &km
	}
	if sample.Minutes != nil && *sample.Minutes >= 0 {
		nav.minutes = sample.Minutes
	}
	if sample.Arrival != nil && *sample.Arrival >= -100 && *sample.Arrival <= 100 {
		nav.arrival = sample.Arrival
	}
	return nav
}

type browserNavigation struct {
	Name        string           `json:"name,omitempty"`
	Destination *browserWaypoint `json:"destination,omitempty"`
	RemainingKM *float64         `json:"remainingKm,omitempty"`
	Minutes     *float64         `json:"minutes,omitempty"`
	Arrival     *float64         `json:"arrivalPercent,omitempty"`
	Path        [][2]float64     `json:"path,omitempty"`
	PathStatus  string           `json:"pathStatus,omitempty"`
}

type navigationPlan struct {
	mu            sync.Mutex
	target        coordinate
	path          []coordinate
	cursor        int
	lastFixAt     time.Time
	plannedFrom   coordinate
	nextRequest   time.Time
	offRouteSince time.Time
	inFlight      bool
}

func (p *navigationPlan) remaining(ctx context.Context, fix gpsFix, amap *amapClient, now time.Time) ([][2]float64, string) {
	p.mu.Lock()
	path := p.trim(fix)
	// Replan when the car is off the cached route or has moved substantially.
	// Clients sharing a trip link also share one request budget.
	needsPlan := len(path) == 0 || distanceKM(p.plannedFrom, fix.point) >= 0.5
	if len(path) == 0 && len(p.path) > 1 {
		if p.offRouteSince.IsZero() {
			p.offRouteSince = now
		}
		if now.Sub(p.offRouteSince) >= 4*time.Second && p.nextRequest.Sub(now) < 10*time.Second {
			p.nextRequest = now
		}
	} else {
		p.offRouteSince = time.Time{}
	}
	if p.inFlight || now.Before(p.nextRequest) || !needsPlan {
		inFlight := p.inFlight
		p.mu.Unlock()
		if len(path) > 0 {
			return path, "ready"
		}
		if inFlight {
			return nil, "planning"
		}
		return nil, "unavailable"
	}
	p.inFlight = true
	p.offRouteSince = time.Time{}
	p.nextRequest = now.Add(15 * time.Second)
	p.mu.Unlock()

	ctx, cancel := context.WithTimeout(ctx, 1800*time.Millisecond)
	defer cancel()
	points, err := amap.drivingPath(ctx, fix.point, p.target)
	p.mu.Lock()
	defer p.mu.Unlock()
	p.inFlight = false
	if err == nil {
		p.path, p.cursor, p.lastFixAt, p.plannedFrom = points, 0, time.Time{}, fix.point
		path = p.trim(fix)
	} else if !errors.Is(err, context.Canceled) {
		p.nextRequest = now.Add(30 * time.Second)
		log.Printf("Amap live driving route unavailable: %v", err)
	}
	if len(path) > 0 {
		return path, "ready"
	}
	return nil, "unavailable"
}

// trim advances along the provider's road geometry as fresh GPS fixes arrive.
// When a fix is off-route, leave the dashed line empty until a new plan is available.
// The caller holds the plan lock.
func (p *navigationPlan) trim(fix gpsFix) [][2]float64 {
	if len(p.path) < 2 {
		return nil
	}
	longitudeScale := math.Cos(fix.point.lat * math.Pi / 180)
	bestDistance, bestSegment := 0.09, -1
	var bestPoint coordinate
	start := p.cursor
	if fix.at.Before(p.lastFixAt) {
		start = 0
	}
	for i := start; i < len(p.path)-1; i++ {
		a, b := p.path[i], p.path[i+1]
		dx, dy := (b.lon-a.lon)*longitudeScale, b.lat-a.lat
		if dx == 0 && dy == 0 {
			continue
		}
		fraction := ((fix.point.lon-a.lon)*longitudeScale*dx + (fix.point.lat-a.lat)*dy) / (dx*dx + dy*dy)
		fraction = max(0, min(1, fraction))
		point := coordinate{lat: a.lat + (b.lat-a.lat)*fraction, lon: a.lon + (b.lon-a.lon)*fraction}
		if distance := distanceKM(point, fix.point); distance < bestDistance {
			bestDistance, bestSegment, bestPoint = distance, i, point
		}
	}
	if bestSegment < 0 {
		return nil
	}
	if !fix.at.Before(p.lastFixAt) {
		p.cursor, p.lastFixAt = bestSegment, fix.at
	}
	out := make([][2]float64, 1, len(p.path)-bestSegment)
	out[0] = browserPoint(bestPoint)
	for _, point := range p.path[bestSegment+1:] {
		if next := browserPoint(point); next != out[len(out)-1] {
			out = append(out, next)
		}
	}
	if len(out) < 2 {
		return nil
	}
	return out
}

func (a *amapClient) drivingPath(ctx context.Context, from, to coordinate) ([]coordinate, error) {
	raw, err := a.get(ctx, "/v5/direction/driving", url.Values{
		"origin": {mapLocation(gcj02(from))}, "destination": {mapLocation(gcj02(to))},
		"show_fields": {"polyline"},
	})
	if err != nil {
		return nil, err
	}
	var result struct {
		Status string
		Code   string `json:"infocode"`
		Route  struct {
			Paths []struct {
				Steps []struct{ Polyline string }
			}
		}
	}
	if json.Unmarshal(raw, &result) != nil || result.Status != "1" {
		return nil, amapResponseError(result.Code)
	}
	if len(result.Route.Paths) == 0 {
		return nil, errors.New("Amap returned no driving route")
	}
	var points []coordinate
	for _, step := range result.Route.Paths[0].Steps {
		for pair := range strings.SplitSeq(step.Polyline, ";") {
			rawLon, rawLat, ok := strings.Cut(pair, ",")
			lon, lonErr := strconv.ParseFloat(rawLon, 64)
			lat, latErr := strconv.ParseFloat(rawLat, 64)
			if !ok || latErr != nil || lonErr != nil || !(math.Abs(lat) <= 90 && math.Abs(lon) <= 180) {
				return nil, errors.New("Amap returned invalid driving geometry")
			}
			lon, lat = coordtransform.GCJ02toWGS84(lon, lat)
			point := coordinate{lat: lat, lon: lon}
			if len(points) == 0 || point != points[len(points)-1] {
				points = append(points, point)
			}
		}
	}
	if len(points) < 2 {
		return nil, errors.New("Amap returned no driving geometry")
	}
	return points, nil
}
