package main

import "time"

// Only the inputs needed for enrichment survive a restart. No MQTT, database,
// webhook or app credentials are serialized. Other alerts already have a card.
type queuedNotification struct {
	skipped        bool
	PrimaryDone    bool
	LocationHidden bool
	SentGroups     map[string]bool
	Requeued       time.Time
	CarID          int
	Name, Kind     string
	At             time.Time
	Charge         *pendingCharge
	Trip           *pendingTrip
	Card           *feishuCard
	Failures       int
	LastError      string
	RetryAt        time.Time
}

type pendingCharge struct {
	Start, End                  time.Time
	From, To, Target            *int
	StartRange, EndRange, Added *float64
	Duration                    time.Duration
	Status                      string
	Scheduled, Unplugged        bool
}

type pendingFix struct {
	Lat, Lon float64
	At       time.Time
}

func saveFix(f *gpsFix) *pendingFix {
	if f == nil {
		return nil
	}
	return &pendingFix{f.point.lat, f.point.lon, f.at}
}
func (f *pendingFix) restore() *gpsFix {
	if f == nil {
		return nil
	}
	return &gpsFix{coordinate{f.Lat, f.Lon}, f.At}
}

type pendingLeg struct {
	From, To         pendingFix
	KM, Wh, Measured float64
}
type pendingTrip struct {
	Series                                []tripPoint
	Start, End                            time.Time
	First, Last                           *pendingFix
	Partial                               bool
	Gaps                                  int
	Legs                                  []pendingLeg
	Battery, StartBattery, EndBattery     *int
	Range, StartRange, EndRange, Avg, Max *float64
	Destination                           string
	KM, Minutes, Arrival                  *float64
}

func queuePayload(e event) queuedNotification {
	n := queuedNotification{LocationHidden: e.locationHidden, CarID: e.carID, Name: e.carName, Kind: e.kind, At: e.observedAt}
	if c := e.charge; c != nil {
		n.Charge = &pendingCharge{c.start, c.end, c.from, c.to, c.target, c.startRangeKM, c.endRangeKM, c.added, c.duration, c.status, c.futureSchedule, c.unplugged}
	} else if r := e.route; r != nil {
		t := &pendingTrip{Series: r.series, Start: r.started, End: r.ended, First: saveFix(r.first), Last: saveFix(r.last), Partial: r.partial, Gaps: r.gaps, Battery: e.battery, Range: e.ratedRangeKM, Legs: make([]pendingLeg, len(r.legs))}
		for i, l := range r.legs {
			t.Legs[i] = pendingLeg{*saveFix(&l.from), *saveFix(&l.to), l.km, l.wh, l.measuredSeconds}
		}
		if m := e.tripMetrics; m != nil {
			t.StartBattery, t.EndBattery = m.start.battery, m.end.battery
			t.StartRange, t.EndRange = m.start.ratedRangeKM, m.end.ratedRangeKM
			t.Avg, t.Max = m.averageSpeed, m.maxSpeed
		}
		if v := e.navigation; v != nil {
			t.Destination, t.KM, t.Minutes, t.Arrival = v.name, v.km, v.minutes, v.arrival
		}
		n.Trip = t
	} else {
		card := formatVehicleAlert(e)
		n.Card = &card
	}
	return n
}

func (n queuedNotification) event(cfg config, live *liveTripMap) event {
	e := event{carID: n.CarID, carName: n.Name, kind: n.Kind, observedAt: n.At, occurredAt: n.At, zone: cfg.reportZone}
	if c := n.Charge; c != nil {
		e.charge = &chargeSummary{start: c.Start, end: c.End, from: c.From, to: c.To, target: c.Target, startRangeKM: c.StartRange, endRangeKM: c.EndRange, added: c.Added, duration: c.Duration, status: c.Status, futureSchedule: c.Scheduled, unplugged: c.Unplugged}
	}
	if t := n.Trip; t != nil {
		r := &tripMap{series: t.Series, carID: n.CarID, started: t.Start, ended: t.End, partial: t.Partial, gaps: t.Gaps, first: t.First.restore(), last: t.Last.restore(), legs: make([]tripLeg, len(t.Legs)), live: live}
		if t.First != nil && t.Last != nil && *t.First == *t.Last {
			r.last = r.first
		}
		for i, l := range t.Legs {
			r.legs[i] = tripLeg{*l.From.restore(), *l.To.restore(), l.KM, l.Wh, l.Measured}
		}
		e.route, e.battery, e.ratedRangeKM = r, t.Battery, t.Range
		if e.kind == driveEnd {
			e.tripMetrics = &tripMetrics{start: tripReadings{battery: t.StartBattery, ratedRangeKM: t.StartRange}, end: tripReadings{battery: t.EndBattery, ratedRangeKM: t.EndRange}, averageSpeed: t.Avg, maxSpeed: t.Max, price: cfg.prices.electric, bands: cfg.rangeBands}
		}
		if t.Destination != "" || t.KM != nil || t.Minutes != nil || t.Arrival != nil {
			e.navigation = &activeNavigation{name: t.Destination, km: t.KM, minutes: t.Minutes, arrival: t.Arrival}
		}
	}
	return e
}
