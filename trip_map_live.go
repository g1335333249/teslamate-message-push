package main

import (
	"context"
	"log"
	"strconv"
	"sync"
	"time"
)

type liveTripMap struct {
	mu         sync.Mutex
	route      tripMap
	fix        *gpsFix
	closed     bool
	pages      *tripMapPages
	token      string
	names      [2]string
	style      mapStyle
	speed      *float64
	navigation *activeNavigation
	plan       *navigationPlan
}

func (m *liveTripMap) setSpeed(speed *float64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.speed = speed
}

func (m *liveTripMap) setNavigation(nav *activeNavigation) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.navigation = nav
	if nav == nil || nav.target == nil {
		m.plan = nil
	} else if m.plan == nil || m.plan.target != *nav.target {
		m.plan = &navigationPlan{target: *nav.target}
	}
}

func (m *liveTripMap) update(route tripMap) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.route, m.fix = route, route.last
}

func (m *liveTripMap) publish(pages *tripMapPages, now time.Time, token string, names [2]string, style mapStyle) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.pages == pages && m.token != "" {
		if len(m.token) > 16 {
			expires, _ := strconv.ParseInt(m.token[:16], 16, 64)
			if expires > now.Unix() {
				token = m.token
			} else {
				pages.live.Delete(m.token)
			}
		}
		for i, name := range names {
			if name == "" || name == "暂无定位" || name == "暂无地点名称" {
				names[i] = m.names[i]
			}
		}
	}
	// An active link can still be opened after a restart. The saved copy
	// indicates that updates stopped if there is no longer an in-memory session.
	if err := pages.saveSnapshot(now, token, liveBrowserTrip(m.route, m.fix, names, pages.zone, style, true)); err != nil {
		return "", err
	}
	m.pages, m.token, m.names, m.style = pages, token, names, style
	if !m.closed {
		pages.live.Store(token, m)
	} else {
		pages.live.Delete(token)
	}
	return token, nil
}

func (m *liveTripMap) snapshot(ctx context.Context, now time.Time) browserTrip {
	m.mu.Lock()
	route, fix, names := m.route, m.fix, m.names
	zone, style, closed := m.pages.zone, m.style, m.closed
	m.mu.Unlock()
	// The tracker only appends to the legs slice. Existing legs and GPS
	// samples are immutable, so this snapshot can be read outside the lock.
	out := liveBrowserTrip(route, fix, names, zone, style, closed)
	if !closed {
		m.addTelemetry(ctx, &out, fix, style.amap, now)
	}
	return out
}

func (m *liveTripMap) addTelemetry(ctx context.Context, out *browserTrip, fix *gpsFix, amap *amapClient, now time.Time) {
	m.mu.Lock()
	matches := !m.closed && (out.Source == nil || m.route.partial ||
		m.route.started.Sub(out.Source.Started).Abs() <= 45*time.Second)
	speed, nav, plan := m.speed, m.navigation, m.plan
	if m.pages != nil && m.pages.hub != nil && m.pages.hub.latest.Load().on("privacy") {
		nav = nil
	}
	m.mu.Unlock()
	if !matches {
		return
	}
	out.Speed = speed
	if nav != nil {
		out.Navigation = mapNavigation(ctx, nav, plan, fix, amap, now)
		// Do not paint a route that was cleared or replaced during the upstream request.
		m.mu.Lock()
		defer m.mu.Unlock()
		if m.closed || m.plan != plan || m.navigation == nil {
			out.Navigation = nil
		}
	}
}

func mapNavigation(ctx context.Context, nav *activeNavigation, plan *navigationPlan, fix *gpsFix, amap *amapClient, now time.Time) *browserNavigation {
	out := &browserNavigation{Name: nav.name, RemainingKM: nav.km, Minutes: nav.minutes, Arrival: nav.arrival}
	if nav.target == nil {
		out.PathStatus = "missing_destination"
		return out
	}
	out.Destination = &browserWaypoint{Point: browserPoint(*nav.target), Name: nav.name}
	switch {
	case fix == nil || now.Sub(fix.at) > maxGPSGap:
		out.PathStatus = "waiting_location"
	case distanceKM(fix.point, *nav.target) <= 0.02:
		out.PathStatus = "near_destination"
	case amap == nil:
		out.PathStatus = "unconfigured"
	case gcj02(fix.point) == fix.point || gcj02(*nav.target) == *nav.target:
		out.PathStatus = "outside_coverage"
	default:
		out.Path, out.PathStatus = plan.remaining(ctx, *fix, amap, now)
	}
	return out
}

func (m *liveTripMap) close(route tripMap) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed && !(route.hasCompleteGPS() && !m.route.hasCompleteGPS()) {
		return
	}
	if route.last != m.route.last {
		m.fix = route.last
	}
	m.route, m.closed = route, true
	if m.pages == nil {
		return
	}
	if err := m.pages.saveSnapshot(time.Now(), m.token, liveBrowserTrip(route, m.fix, m.names, m.pages.zone, m.style, true)); err != nil {
		log.Printf("save final interactive route: %v", err)
		return
	}
	m.pages.live.Delete(m.token)
}

func liveBrowserTrip(route tripMap, fix *gpsFix, names [2]string, zone *time.Location, style mapStyle, closed bool) browserTrip {
	energyRoute := route
	if route.ended.IsZero() && route.last != nil {
		energyRoute.ended = route.last.at
	}
	legs, _, levels := energyRoute.energyLegs(style.lowWhKM, style.highWhKM)
	out := buildBrowserTrip(&route, legs, levels, names, zone, style)
	switch {
	case !closed:
		out.State = "driving"
		out.To = nil
	case !route.ended.IsZero():
		out.State = "ended"
	default:
		out.State = "interrupted"
	}
	if fix != nil {
		out.Updated = fix.at.In(zone).Format("15:04:05")
		out.FixAt = &fix.at
		if out.State == "ended" && out.To == nil {
			out.To = &browserWaypoint{Point: browserPoint(fix.point), Name: names[1]}
		} else if out.State != "ended" {
			out.Current = &browserWaypoint{Point: browserPoint(fix.point)}
		}
	}
	return out
}

func (m *liveTripMap) saveComparison(text string) {
	if text == "" {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.route.comparison = text
	if m.closed && m.pages != nil {
		if err := m.pages.saveSnapshot(time.Now(), m.token, liveBrowserTrip(m.route, m.fix, m.names, m.pages.zone, m.style, true)); err != nil {
			log.Printf("save comparison: %v", err)
		}
	}
}
