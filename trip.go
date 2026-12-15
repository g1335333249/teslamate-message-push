package main

import (
	"encoding/json"
	"math"
	"strconv"
	"time"
)

const (
	driveGrace = 2 * time.Second
	maxGPSGap  = 90 * time.Second
)

type coordinate struct {
	lat, lon float64
}

func parseLocation(value string) (coordinate, bool) {
	var location struct {
		Lat *float64 `json:"latitude"`
		Lon *float64 `json:"longitude"`
	}
	if json.Unmarshal([]byte(value), &location) != nil || location.Lat == nil || location.Lon == nil {
		return coordinate{}, false
	}
	p := coordinate{*location.Lat, *location.Lon}
	return p, math.Abs(p.lat) <= 90 && math.Abs(p.lon) <= 180
}

func distanceKM(a, b coordinate) float64 {
	const radians = math.Pi / 180
	dLat := (b.lat - a.lat) * radians
	dLon := (b.lon - a.lon) * radians
	h := math.Pow(math.Sin(dLat/2), 2) + math.Cos(a.lat*radians)*math.Cos(b.lat*radians)*math.Pow(math.Sin(dLon/2), 2)
	return 12742 * math.Asin(math.Sqrt(min(1, h)))
}

type gpsFix struct {
	point coordinate
	at    time.Time
}

type tripLeg struct {
	from, to                gpsFix
	km, wh, measuredSeconds float64
}

type trip struct {
	series                 []tripPoint
	reading                tripPoint
	recovered              float64
	carID                  int
	started, ended         time.Time
	partial                bool
	first, last            *gpsFix
	legs                   []tripLeg
	gaps                   int
	startNotice, endNotice *event
	metrics                tripMetrics
	live                   *liveTripMap

	lastPowerAt            time.Time
	kw                     float64
	hasPower, disconnected bool
	wh, measuredSeconds    float64
}

func (t *trip) breakTrace() {
	t.disconnected = true
	t.hasPower = false
}

func (t *trip) measure(now time.Time) {
	if t.hasPower && t.last != nil && now.After(t.lastPowerAt) {
		until := minTime(now, t.last.at.Add(maxGPSGap))
		if until.After(t.lastPowerAt) {
			seconds := until.Sub(t.lastPowerAt).Seconds()
			t.wh += t.kw * seconds / 3.6
			t.recovered += max(0, -t.kw) * seconds / 3.6
			t.measuredSeconds += seconds
		}
	}
	t.lastPowerAt = now
}

func (t *trip) power(value string, scale float64, now time.Time) {
	t.measure(now)
	level, err := strconv.ParseFloat(value, 64)
	t.kw = level * scale
	t.hasPower = err == nil && !math.IsNaN(t.kw) && math.Abs(t.kw) <= 2000
}

func (t *trip) location(point coordinate, now time.Time) {
	sample := t.reading
	sample.Point = browserPoint(point)
	sample.At = now.UnixMilli()
	sample.Gap = t.last != nil
	if t.last != nil {
		delta := now.Sub(t.last.at)
		km := distanceKM(t.last.point, point)
		if !t.disconnected && delta > 0 && delta <= maxGPSGap && km <= 0.05+delta.Hours()*300 {
			t.measure(now)
			sample.Gap = false
			sample.Recovered = t.recovered
			if t.measuredSeconds >= delta.Seconds()*.9 {
				power := t.wh * 3.6 / t.measuredSeconds
				sample.Power = &power
			}
			t.legs = append(t.legs, tripLeg{
				from: *t.last, to: gpsFix{point, now}, km: km, wh: t.wh, measuredSeconds: t.measuredSeconds,
			})
		} else if delta > 0 {
			t.gaps++
		}
	}
	t.recovered = 0
	t.series = append(t.series, sample)
	fix := &gpsFix{point, now}
	if t.first == nil {
		t.first = fix
	}
	t.last = fix
	t.lastPowerAt = now
	t.wh, t.measuredSeconds = 0, 0
	t.disconnected = false
}

func (t *trip) finish(notice event, now time.Time) {
	t.measure(now)
	t.hasPower = false
	t.ended = now
	t.endNotice = &notice
}

type tripMap struct {
	series         []tripPoint
	comparison     string
	carID          int
	started, ended time.Time
	first, last    *gpsFix
	legs           []tripLeg
	partial        bool
	gaps           int
	live           *liveTripMap
}

func (t *trip) mapSnapshot() tripMap {
	return tripMap{
		series: t.series, carID: t.carID, started: t.started, ended: t.ended, first: t.first, last: t.last,
		legs: t.legs, partial: t.partial, gaps: t.gaps,
	}
}

func (t *trip) notices(now time.Time) (out []event) {
	if t.startNotice != nil && !now.Before(t.started.Add(driveGrace)) {
		notice := *t.startNotice
		notice.route = &tripMap{started: t.started, first: t.first, live: t.live}
		out = append(out, notice)
		t.startNotice = nil
	}
	if t.endNotice != nil && !now.Before(t.ended.Add(driveGrace)) {
		notice := *t.endNotice
		metrics := t.metrics
		metrics.averageSpeed = t.metrics.odometerAverage(t.ended.Sub(t.started))
		notice.tripMetrics = &metrics
		if metrics.end.battery != nil {
			notice.battery = metrics.end.battery
		}
		snapshot := t.mapSnapshot()
		notice.route = &snapshot
		if t.live != nil {
			t.live.close(snapshot)
			snapshot.live = t.live
		}
		out = append(out, notice)
		t.endNotice = nil
	}
	return out
}

func minTime(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}

type energyBand uint8

const energyMissing energyBand = 0

type energyLeg struct {
	tripLeg
	band energyBand
}

func (t tripMap) energyLegs(low, high float64) ([]energyLeg, float64, []energyLevel) {
	const windows = 10
	type interval struct {
		knownKM, wh, measured, seconds float64
	}
	var sums [windows]interval
	windowSize := max(time.Nanosecond, t.ended.Sub(t.started)/windows)
	type section struct {
		tripLeg
		window int
	}
	sections := make([]section, 0, len(t.legs))
	var distance float64
	for _, leg := range t.legs {
		distance += leg.km
		for from := leg.from; from.at.Before(leg.to.at); {
			index := int(max(0, min(windows-1, from.at.Sub(t.started)/windowSize)))
			to := leg.to
			if boundary := t.started.Add(time.Duration(index+1) * windowSize); index < windows-1 && boundary.Before(to.at) {
				to = leg.fixAt(boundary)
			}
			seconds := to.at.Sub(from.at).Seconds()
			fraction := seconds / leg.to.at.Sub(leg.from.at).Seconds()
			slice := tripLeg{from, to, leg.km * fraction, leg.wh * fraction, leg.measuredSeconds * fraction}
			sections = append(sections, section{slice, index})
			window := &sums[index]
			window.knownKM += slice.km * min(1, slice.measuredSeconds/seconds)
			window.wh += slice.wh
			window.measured += slice.measuredSeconds
			window.seconds += seconds
			from = to
		}
	}
	const minCoverage = 0.6
	var rates [windows]float64
	for i, w := range sums {
		rates[i] = math.NaN()
		if w.measured >= w.seconds*minCoverage && w.knownKM >= 0.02 {
			rates[i] = math.Round(w.wh/w.knownKM*10) / 10
		}
	}
	peak := math.Inf(-1)
	for _, s := range sections {
		rate := rates[s.window]
		if !math.IsNaN(rate) && s.measuredSeconds >= s.to.at.Sub(s.from.at).Seconds()*minCoverage {
			peak = max(peak, rate)
		}
	}
	levels := tripEnergyScale(peak, low, high)
	out := make([]energyLeg, 0, len(sections))
	for _, s := range sections {
		band := energyMissing
		rate := rates[s.window]
		if !math.IsNaN(rate) && s.measuredSeconds >= s.to.at.Sub(s.from.at).Seconds()*minCoverage {
			for i := len(levels) - 1; i >= 1; i-- {
				if i == 1 || rate >= levels[i].lower {
					band = energyBand(i)
					break
				}
			}
		}
		out = append(out, energyLeg{s.tripLeg, band})
	}
	return out, distance, levels
}

func (leg tripLeg) fixAt(at time.Time) gpsFix {
	fraction := float64(at.Sub(leg.from.at)) / float64(leg.to.at.Sub(leg.from.at))
	from, to := leg.from.point, leg.to.point
	lat := from.lat + (to.lat-from.lat)*fraction
	lon := from.lon + math.Remainder(to.lon-from.lon, 360)*fraction
	return gpsFix{coordinate{lat, math.Remainder(lon, 360)}, at}
}
