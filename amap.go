package main

import (
	"bytes"
	"context"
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

	"github.com/qichengzx/coordtransform"
)

const amapBaseURL = "https://restapi.amap.com"

type amapClient struct {
	baseURL string
	key     string
}

func gcj02(p coordinate) coordinate {
	lon, lat := coordtransform.WGS84toGCJ02(p.lon, p.lat)
	return coordinate{lat: lat, lon: lon}
}

func amapProjection(p coordinate) (float64, float64) {
	return mercator(gcj02(p))
}

func mapLocation(p coordinate) string {
	return fmt.Sprintf("%.6f,%.6f", p.lon, p.lat)
}

func tripPlaceNames(ctx context.Context, amap *amapClient, first, last *gpsFix, origin, destination string) [2]string {
	names := [2]string{origin, destination}
	var lookups sync.WaitGroup
	for i, fix := range []*gpsFix{first, last} {
		if names[i] != "" {
			continue
		}
		if fix == nil {
			names[i] = "暂无定位"
			continue
		}
		names[i] = "暂无地点名称"
		if amap == nil || gcj02(fix.point) == fix.point {
			continue
		}
		lookups.Add(1)
		go func() {
			defer lookups.Done()
			address, err := amap.address(ctx, fix.point)
			if err != nil {
				log.Printf("Amap place name unavailable: %v", err)
			} else if address != "" {
				names[i] = address
			}
		}()
	}
	lookups.Wait()
	return names
}

func (a *amapClient) get(ctx context.Context, path string, params url.Values) ([]byte, error) {
	params.Set("key", a.key)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, a.baseURL+path+"?"+params.Encode(), nil)
	if err != nil {
		return nil, fmt.Errorf("invalid Amap request")
	}
	req.Header.Set("User-Agent", "TeslaMate-Message-Push")
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("Amap request failed")
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("Amap returned HTTP %d", res.StatusCode)
	}
	return io.ReadAll(io.LimitReader(res.Body, 5<<20))
}

func (a *amapClient) address(ctx context.Context, p coordinate) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	raw, err := a.get(ctx, "/v3/geocode/regeo", url.Values{
		"location": {mapLocation(gcj02(p))}, "extensions": {"base"}, "radius": {"100"},
	})
	if err != nil {
		return "", err
	}
	var result struct {
		Status string
		Code   string `json:"infocode"`
		Place  struct {
			Address json.RawMessage `json:"formatted_address"`
		} `json:"regeocode"`
	}
	if err := json.Unmarshal(raw, &result); err != nil || result.Status != "1" {
		return "", amapResponseError(result.Code)
	}
	var address string
	_ = json.Unmarshal(result.Place.Address, &address)
	return strings.Join(strings.Fields(address), " "), nil
}

func (a *amapClient) staticMap(ctx context.Context, view mapViewport) (image.Image, image.Rectangle, error) {
	const maxNativeZoom = 17
	nativeZoom := min(maxNativeZoom, max(1, view.zoom))
	scale := view.world / math.Ldexp(tileSize, nativeZoom)
	width, height := int(float64(mapWidth)/scale), int(float64(mapHeight)/scale)
	if width < 1 || height < 1 || width > 1024 || height > 1024 {
		return nil, image.Rectangle{}, fmt.Errorf("Amap image dimensions are outside the supported range")
	}
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	raw, err := a.get(ctx, "/v3/staticmap", url.Values{
		"location": {mapLocation(view.center())},
		"zoom":     {strconv.Itoa(nativeZoom)},
		"size":     {fmt.Sprintf("%d*%d", width, height)},
		"scale":    {"1"},
	})
	if err != nil {
		return nil, image.Rectangle{}, err
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(raw))
	if err != nil {
		var result struct {
			Code string `json:"infocode"`
		}
		_ = json.Unmarshal(raw, &result)
		return nil, image.Rectangle{}, amapResponseError(result.Code)
	}
	if cfg.Width != width || cfg.Height != height {
		return nil, image.Rectangle{}, fmt.Errorf("Amap returned unexpected image dimensions")
	}
	base, _, err := image.Decode(bytes.NewReader(raw))
	if err != nil {
		return nil, image.Rectangle{}, fmt.Errorf("cannot decode Amap image")
	}
	// Center the entire source image at the same scale used for the track so its
	// attribution stays visible and roads and GPS points line up.
	left := (float64(mapWidth) - float64(width)*scale) / 2
	top := (float64(mapHeight) - float64(height)*scale) / 2
	rect := image.Rect(int(math.Round(left)), int(math.Round(top)),
		int(math.Round(float64(mapWidth)-left)), int(math.Round(float64(mapHeight)-top)))
	return base, rect, nil
}

func amapResponseError(code string) error {
	if n, err := strconv.Atoi(code); err == nil {
		return fmt.Errorf("Amap returned API code %d", n)
	}
	return fmt.Errorf("Amap returned an invalid response")
}
