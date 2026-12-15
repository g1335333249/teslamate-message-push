package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const amapScriptURL = "https://webapi.amap.com/maps"

type browserAMap struct {
	key, securityCode string
}

func (a *browserAMap) scriptURL() string {
	return amapScriptURL + "?" + url.Values{"v": {"2.0"}, "key": {a.key}}.Encode()
}

func (p *tripMapPages) serveAMap(w http.ResponseWriter, r *http.Request) {
	if _, ok := p.routeData(w, r, false); !ok {
		return
	}
	// The browser map only uses the JS API's map bootstrap and style
	// endpoints. Do not give map link holders a general Web API proxy.
	path := r.PathValue("api")
	var host string
	switch path {
	case "v4/map/styles":
		host = "webapi.amap.com"
	case "v3/log/init", "v3/iasd/init":
		host = "restapi.amap.com"
	default:
		http.NotFound(w, r)
		return
	}
	query := r.URL.Query()
	if callback := query.Get("callback"); len(callback) > 128 || strings.ContainsFunc(callback, func(ch rune) bool {
		return !strings.ContainsRune("abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789_$.", ch)
	}) {
		http.Error(w, "无效的高德请求", http.StatusBadRequest)
		return
	}
	query.Set("key", p.amap.key)
	query.Set("jscode", p.amap.securityCode)
	upstream := url.URL{Scheme: "https", Host: host, Path: "/" + path, RawQuery: query.Encode()}
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, upstream.String(), nil)
	if err != nil {
		http.Error(w, "高德底图暂不可用", http.StatusBadGateway)
		return
	}
	if public, err := url.Parse(p.publicURL); err == nil {
		req.Header.Set("Referer", (&url.URL{Scheme: public.Scheme, Host: public.Host, Path: "/"}).String())
	}
	res, err := amapHTTPClient.Do(req)
	if err != nil {
		http.Error(w, "高德底图暂不可用", http.StatusBadGateway)
		return
	}
	defer res.Body.Close()
	const maxMapResponse = 4 << 20
	data, err := io.ReadAll(io.LimitReader(res.Body, maxMapResponse+1))
	if err != nil || res.StatusCode != http.StatusOK || len(data) > maxMapResponse || bytes.Contains(data, []byte(p.amap.securityCode)) {
		http.Error(w, "高德底图暂不可用", http.StatusBadGateway)
		return
	}
	contentType := "text/javascript; charset=utf-8"
	if json.Valid(data) {
		contentType = "application/json"
	}
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Write(data)
}

func (t *browserTrip) toGCJ02() {
	project := func(point [2]float64) [2]float64 {
		return browserPoint(gcj02(coordinate{lat: point[0], lon: point[1]}))
	}
	for _, waypoint := range []*browserWaypoint{t.From, t.To, t.Current} {
		if waypoint != nil {
			waypoint.Point = project(waypoint.Point)
		}
	}
	for i := range t.Samples {
		t.Samples[i].Point = project(t.Samples[i].Point)
	}
	for i := range t.Segments {
		for j, point := range t.Segments[i].Points {
			t.Segments[i].Points[j] = project(point)
		}
	}
	if t.Navigation != nil {
		if destination := t.Navigation.Destination; destination != nil {
			destination.Point = project(destination.Point)
		}
		for i, point := range t.Navigation.Path {
			t.Navigation.Path[i] = project(point)
		}
	}
}
