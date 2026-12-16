package main

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"embed"
	"encoding/json"
	"fmt"
	"image"
	"io"
	"log"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	bolt "go.etcd.io/bbolt"
)

const (
	routeLinkTTL = 7 * 24 * time.Hour
	osmTiles     = "https://tile.openstreetmap.org/{z}/{x}/{y}.png"
)

var tripMapsBucket = []byte("trip_map_links")

//go:embed webmap/*
var tripMapAssets embed.FS

var tripMapAssetVersion = func() string {
	script, _ := tripMapAssets.ReadFile("webmap/trip.js")
	styles, _ := tripMapAssets.ReadFile("webmap/trip.css")
	hash := sha256.New()
	hash.Write(script)
	hash.Write(styles)
	replay, _ := tripMapAssets.ReadFile("webmap/replay.js")
	hash.Write(replay)
	return fmt.Sprintf("%x", hash.Sum(nil)[:8])
}()

type tripMapPages struct {
	hub                      *settingsHub
	ttl                      time.Duration
	publicURL                string
	tileURL, tileAttribution string
	tileMaxZoom              int
	zone                     *time.Location
	store                    *usageStore
	live                     sync.Map
	active                   sync.Map
	amap                     *browserAMap
	historyDB                *sql.DB
	carIDs                   map[int]bool
	style                    mapStyle
}

type browserWaypoint struct {
	Point [2]float64 `json:"point"`
	Name  string     `json:"name,omitempty"`
}

type browserSegment struct {
	Band   energyBand   `json:"band"`
	Points [][2]float64 `json:"points"`
}

type browserTrip struct {
	Samples []tripPoint `json:"samples,omitempty"`
	Offset  int         `json:"offset,omitempty"`
	Spans   [][2]int64  `json:"spans,omitempty"`

	Highlights bool               `json:"highlights,omitempty"`
	Comparison string             `json:"comparison,omitempty"`
	From       *browserWaypoint   `json:"from,omitempty"`
	To         *browserWaypoint   `json:"to,omitempty"`
	Current    *browserWaypoint   `json:"current,omitempty"`
	State      string             `json:"state,omitempty"`
	Updated    string             `json:"updated,omitempty"`
	FixAt      *time.Time         `json:"fixAt,omitempty"`
	Speed      *float64           `json:"speedKmh,omitempty"`
	Navigation *browserNavigation `json:"navigation,omitempty"`
	Started    string             `json:"started,omitempty"`
	Ended      string             `json:"ended,omitempty"`
	Segments   []browserSegment   `json:"segments"`
	Bands      [2]float64         `json:"bands"`
	Levels     []energyLevel      `json:"levels,omitempty"`
	Source     *tripMapSource     `json:"source,omitempty"`
}

func (p *tripMapPages) button(route *tripMap, legs []energyLeg, levels []energyLevel, names [2]string, style mapStyle) (cardElement, bool) {
	if p == nil || route == nil || p.store == nil || (route.first == nil && route.live == nil) {
		return cardElement{}, false
	}
	now := time.Now()
	ttl := p.ttl
	if p.hub != nil {
		cfg := p.hub.latest.Load()
		if !cfg.on("maps") {
			return cardElement{}, false
		}
		ttl = time.Duration(cfg.number("TRIP_MAP_TTL_HOURS")) * time.Hour
	}
	if ttl <= 0 {
		ttl = routeLinkTTL
	}
	token := fmt.Sprintf("%016x-%s", now.Add(ttl).Unix(), rand.Text())
	var err error
	if route.live != nil {
		token, err = route.live.publish(p, now, token, names, style)
	} else {
		err = p.saveSnapshot(now, token, buildBrowserTrip(route, legs, levels, names, p.zone, style))
	}
	if err != nil {
		log.Printf("save interactive map: %v", err)
		return cardElement{}, false
	}
	return cardElement{Tag: "button", Type: "primary", Text: plain("打开交互地图"),
		URL: p.publicURL + "/trip-maps/" + token + "/"}, true
}

func (p *tripMapPages) saveSnapshot(now time.Time, token string, snapshot browserTrip) error {
	data, err := json.Marshal(snapshot)
	if err != nil || len(data) > 48<<20 {
		return fmt.Errorf("interactive map route cannot be stored")
	}
	if len(data) > 32<<10 {
		var buf bytes.Buffer
		encoder, _ := gzip.NewWriterLevel(&buf, gzip.BestSpeed)
		if _, err = encoder.Write(data); err != nil {
			return err
		}
		if err = encoder.Close(); err != nil {
			return err
		}
		data = buf.Bytes()
	}
	if len(data) > 6<<20 {
		return fmt.Errorf("interactive map route cannot be stored")
	}
	return p.store.saveTripMap(now, token, data)
}

func browserPoint(p coordinate) [2]float64 {
	return [2]float64{math.Round(p.lat*1e6) / 1e6, math.Round(p.lon*1e6) / 1e6}
}

func buildBrowserTrip(route *tripMap, legs []energyLeg, levels []energyLevel, names [2]string, zone *time.Location, style mapStyle) browserTrip {
	out := browserTrip{Samples: append([]tripPoint(nil), route.series...), Comparison: route.comparison, Bands: [2]float64{style.lowWhKM, style.highWhKM}, Levels: levels}
	if route.first != nil {
		out.From = &browserWaypoint{browserPoint(route.first.point), names[0]}
	}
	if !route.ended.IsZero() && route.last != nil && route.last != route.first {
		out.To = &browserWaypoint{browserPoint(route.last.point), names[1]}
	}
	if !route.started.IsZero() {
		out.Started = route.started.In(zone).Format("2006-01-02 15:04")
		if route.carID != 0 && !route.partial {
			out.Source = &tripMapSource{CarID: route.carID, Started: route.started}
		}
	}
	if !route.ended.IsZero() {
		out.Ended = route.ended.In(zone).Format("2006-01-02 15:04")
	}
	var last gpsFix
	for _, leg := range legs {
		if len(out.Samples) > 0 && (len(out.Spans) == 0 || out.Spans[len(out.Spans)-1][1] != int64(leg.band)) {
			out.Spans = append(out.Spans, [2]int64{leg.from.at.UnixMilli(), int64(leg.band)})
		}
		n := len(out.Segments)
		if n == 0 || out.Segments[n-1].Band != leg.band || leg.from != last {
			out.Segments = append(out.Segments, browserSegment{Band: leg.band, Points: [][2]float64{browserPoint(leg.from.point)}})
			n++
		}
		out.Segments[n-1].Points = append(out.Segments[n-1].Points, browserPoint(leg.to.point))
		last = leg.to
	}
	return out
}

func (s *usageStore) saveTripMap(now time.Time, token string, data []byte) error {
	return s.db.Update(func(tx *bolt.Tx) error {
		bucket := tx.Bucket(tripMapsBucket)
		cursor := bucket.Cursor()
		expired := []byte(fmt.Sprintf("%016x.", now.Unix()))
		// The timestamp prefix lets us delete expired links in expiry order.
		var stale []string
		for key, _ := cursor.First(); key != nil && bytes.Compare(key, expired) < 0; key, _ = cursor.Next() {
			stale = append(stale, string(key))
		}
		for _, key := range stale {
			if err := bucket.Delete([]byte(key)); err != nil {
				return err
			}
		}
		if tx.Bucket(extrasBucket).Get([]byte("revoked/"+token)) != nil {
			return fmt.Errorf("map link revoked")
		}
		return bucket.Put([]byte(token), data)
	})
}

func (s *usageStore) readTripMap(token string, now time.Time, includeData bool) (data []byte, found bool, err error) {
	if len(token) < 43 || len(token) > 128 || token[16] != '-' {
		return nil, false, nil
	}
	expires, err := strconv.ParseInt(token[:16], 16, 64)
	if err != nil || expires <= now.Unix() {
		return nil, false, nil
	}
	err = s.db.View(func(tx *bolt.Tx) error {
		raw := tx.Bucket(tripMapsBucket).Get([]byte(token))
		found = raw != nil
		if found && includeData {
			data = bytes.Clone(raw)
		}
		return nil
	})
	if err == nil && bytes.HasPrefix(data, []byte{0x1f, 0x8b}) {
		reader, e := gzip.NewReader(bytes.NewReader(data))
		if e != nil {
			return nil, false, e
		}
		defer reader.Close()
		data, err = io.ReadAll(io.LimitReader(reader, 48<<20))
	}
	return data, found, err
}

func (p *tripMapPages) register(mux *http.ServeMux) {
	for name, kind := range map[string]string{
		"replay.js": "text/javascript; charset=utf-8", "leaflet.js": "text/javascript; charset=utf-8", "trip.js": "text/javascript; charset=utf-8",
		"leaflet.css": "text/css; charset=utf-8", "trip.css": "text/css; charset=utf-8",
		"leaflet.LICENSE": "text/plain; charset=utf-8",
	} {
		mux.HandleFunc("GET /trip-maps/assets/"+name, func(w http.ResponseWriter, r *http.Request) {
			serveTripMapAsset(w, r, name, kind)
		})
	}
	mux.HandleFunc("GET /trip-maps/{token}/{$}", p.servePage)
	mux.HandleFunc("GET /trip-maps/{token}/data.json", p.serveData)
	if p.amap != nil {
		mux.HandleFunc("GET /trip-maps/{token}/_AMapService/{api...}", p.serveAMap)
	}
	if p.tileURL != "" && p.tileURL != osmTiles {
		mux.HandleFunc("GET /trip-maps/{token}/tiles/{z}/{x}/{y}", p.serveTile)
	}
}

func serveTripMapAsset(w http.ResponseWriter, r *http.Request, name, kind string) {
	raw, err := tripMapAssets.ReadFile("webmap/" + name)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", kind)
	w.Header().Set("Cache-Control", "public, max-age=3600")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Write(raw)
}

func (p *tripMapPages) routeData(w http.ResponseWriter, r *http.Request, includeData bool) ([]byte, bool) {
	if p.hub != nil && !p.hub.latest.Load().on("maps") {
		http.NotFound(w, r)
		return nil, false
	}
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("X-Robots-Tag", "noindex, nofollow")
	data, found, err := p.store.readTripMap(r.PathValue("token"), time.Now(), includeData)
	if err != nil {
		http.Error(w, "路线暂时无法读取", http.StatusServiceUnavailable)
	} else if !found {
		http.Error(w, "行程地图链接无效或已过期，请重新查询最近行程。", http.StatusNotFound)
	}
	return data, err == nil && found
}

func (p *tripMapPages) servePage(w http.ResponseWriter, r *http.Request) {
	if _, ok := p.routeData(w, r, false); !ok {
		return
	}
	body, err := tripMapAssets.ReadFile("webmap/index.html")
	if err != nil {
		http.Error(w, "地图页面暂时无法加载", http.StatusServiceUnavailable)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Referrer-Policy", "origin")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	policy := "default-src 'none'; frame-ancestors 'none'; base-uri 'none'; style-src 'self' 'unsafe-inline';"
	if p.amap == nil {
		policy += " script-src 'self'; img-src 'self' https://tile.openstreetmap.org data:; connect-src 'self'"
	} else {
		// AMap's script redirects to jsapi-service.amap.com, which also
		// serves the SDK modules loaded after initialization.
		policy += " script-src 'self' https://webapi.amap.com https://jsapi-service.amap.com 'unsafe-eval'; worker-src blob:; connect-src 'self' https://*.amap.com https://*.autonavi.com; img-src 'self' https://tile.openstreetmap.org https://*.amap.com https://*.autonavi.com data: blob:"
	}
	w.Header().Set("Content-Security-Policy", policy)
	w.Write(bytes.ReplaceAll(body, []byte("__TRIP_ASSET_VERSION__"), []byte(tripMapAssetVersion)))
}

func (p *tripMapPages) serveData(w http.ResponseWriter, r *http.Request) {
	entry, live := p.live.Load(r.PathValue("token"))
	data, ok := p.routeData(w, r, !live)
	if !ok {
		return
	}
	var route browserTrip
	if live {
		route = entry.(*liveTripMap).snapshot(r.Context(), time.Now())
	} else {
		if err := json.Unmarshal(data, &route); err != nil {
			http.Error(w, "路线暂时无法读取", http.StatusServiceUnavailable)
			return
		}
		if restored, ok := p.restoreStoredTrip(r.Context(), route); ok {
			route = restored
			if route.State == "driving" && route.Source != nil && route.Current != nil && route.FixAt != nil {
				if entry, ok := p.active.Load(route.Source.CarID); ok {
					point := route.Current.Point
					fix := gpsFix{point: coordinate{lat: point[0], lon: point[1]}, at: *route.FixAt}
					entry.(*liveTripMap).addTelemetry(r.Context(), &route, &fix, p.style.amap, time.Now())
				}
			} else if route.State == "ended" {
				if err := p.saveSnapshot(time.Now(), r.PathValue("token"), route); err != nil {
					log.Printf("save restored interactive route: %v", err)
				}
			}
		}
	}
	route.Source = nil
	if p.hub != nil {
		cfg := p.hub.latest.Load()
		route.Highlights = cfg.on("hotspots")
		if cfg.on("privacy") {
			zones, _ := cfg.zones()
			route.hidePlaces(zones)
		}
	}
	if route.State == "driving" && r.URL.Query().Get("stream") == "1" && len(route.Samples) > 0 {
		route.Segments = nil
		count, _ := strconv.Atoi(r.URL.Query().Get("count"))
		last, _ := strconv.ParseInt(r.URL.Query().Get("last"), 10, 64)
		if count > 0 && count <= len(route.Samples) && route.Samples[count-1].At == last {
			route.Offset = count
			route.Samples = route.Samples[count:]
		}
	}
	var amapScript, amapStatus string
	if route.From != nil {
		point := coordinate{lat: route.From.Point[0], lon: route.From.Point[1]}
		if gcj02(point) != point {
			if p.amap == nil {
				amapStatus = "not_configured"
			} else {
				amapScript = p.amap.scriptURL()
				if r.URL.Query().Get("map") == "amap" {
					route.toGCJ02()
				}
			}
		}
	}
	view := struct {
		Route       browserTrip `json:"route"`
		Tiles       string      `json:"tiles"`
		Attribution string      `json:"attribution"`
		NativeZoom  int         `json:"nativeZoom"`
		AMapScript  string      `json:"amapScript,omitempty"`
		AMapStatus  string      `json:"amapStatus,omitempty"`
	}{Route: route, Tiles: osmTiles, Attribution: "© OpenStreetMap contributors", NativeZoom: 19, AMapScript: amapScript, AMapStatus: amapStatus}
	if p.tileURL != "" && p.tileURL != osmTiles {
		view.Tiles = "./tiles/{z}/{x}/{y}"
		view.Attribution = p.tileAttribution
		view.NativeZoom = p.tileMaxZoom
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	json.NewEncoder(w).Encode(view)
}

var mapTileClient = &http.Client{
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

func (p *tripMapPages) serveTile(w http.ResponseWriter, r *http.Request) {
	if _, ok := p.routeData(w, r, false); !ok {
		return
	}
	z, zErr := strconv.Atoi(r.PathValue("z"))
	x, xErr := strconv.Atoi(r.PathValue("x"))
	y, yErr := strconv.Atoi(r.PathValue("y"))
	if zErr != nil || xErr != nil || yErr != nil || z < 0 || z > p.tileMaxZoom || x < 0 || y < 0 || x >= 1<<z || y >= 1<<z {
		http.NotFound(w, r)
		return
	}
	upstream := strings.NewReplacer("{z}", strconv.Itoa(z), "{x}", strconv.Itoa(x), "{y}", strconv.Itoa(y)).Replace(p.tileURL)
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, upstream, nil)
	if err != nil {
		http.Error(w, "底图暂不可用", http.StatusBadGateway)
		return
	}
	req.Header.Set("User-Agent", "TeslaMate-Message-Push route viewer")
	res, err := mapTileClient.Do(req)
	if err != nil {
		http.Error(w, "底图暂不可用", http.StatusBadGateway)
		return
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		http.Error(w, "底图暂不可用", http.StatusBadGateway)
		return
	}
	data, err := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	cfg, kind, decodeErr := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || decodeErr != nil || cfg.Width != tileSize || cfg.Height != tileSize || (kind != "png" && kind != "jpeg") {
		http.Error(w, "底图暂不可用", http.StatusBadGateway)
		return
	}
	w.Header().Set("Content-Type", "image/"+kind)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Write(data)
}

func parseTripMapPublicURL(raw string) (string, error) {
	endpoint, err := url.Parse(raw)
	if err != nil || endpoint.Hostname() == "" || endpoint.User != nil || endpoint.RawQuery != "" || endpoint.ForceQuery || endpoint.Fragment != "" ||
		(endpoint.Scheme != "https" && endpoint.Scheme != "http") {
		return "", fmt.Errorf("TRIP_MAP_PUBLIC_URL must be a reachable HTTP(S) base URL")
	}
	return strings.TrimRight(endpoint.String(), "/"), nil
}
