package main

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"io"
	"log"
	"math"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/qichengzx/coordtransform"
)

const amapBaseURL = "https://restapi.amap.com"

var amapHTTPClient = &http.Client{
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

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
			if err != nil && !errors.Is(err, context.Canceled) {
				log.Printf("Amap place name unavailable (%s): %v", [2]string{"start", "end"}[i], err)
			} else if address != "" {
				names[i] = address
			}
		}()
	}
	lookups.Wait()
	return names
}

func startTripPlaceLookup(ctx context.Context, amap *amapClient, first, last *gpsFix, origin, destination string) <-chan [2]string {
	result := make(chan [2]string, 1)
	go func() { result <- tripPlaceNames(ctx, amap, first, last, origin, destination) }()
	return result
}

func (a *amapClient) get(ctx context.Context, path string, params url.Values) ([]byte, error) {
	params.Set("key", a.key)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, a.baseURL+path+"?"+params.Encode(), nil)
	if err != nil {
		return nil, fmt.Errorf("invalid Amap request")
	}
	req.Header.Set("User-Agent", "TeslaMate-Message-Push")
	const attemptTimeout = 3 * time.Second
	const retryDelay = 200 * time.Millisecond
	for attempt := 1; ; attempt++ {
		attemptCtx, cancel := context.WithTimeout(ctx, attemptTimeout)
		body, retry, err := fetchAmap(req.WithContext(attemptCtx))
		if collecting("apiStats") {
			stats.requests.Add(1)
			var result struct{ Status string }
			if err != nil || json.Unmarshal(body, &result) == nil && result.Status == "0" {
				stats.failed.Add(1)
			}
		}
		cancel()
		if err == nil || !retry {
			return body, err
		}
		if attempt == 2 {
			return nil, fmt.Errorf("%w after %d attempts", err, attempt)
		}
		timer := time.NewTimer(retryDelay)
		select {
		case <-ctx.Done():
			timer.Stop()
			if errors.Is(ctx.Err(), context.Canceled) {
				return nil, context.Canceled
			}
			return nil, err
		case <-timer.C:
		}
	}
}

func fetchAmap(req *http.Request) ([]byte, bool, error) {
	res, err := amapHTTPClient.Do(req)
	if err != nil {
		retry, failure := amapTransportError(err)
		return nil, retry, failure
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, res.StatusCode >= 500 && res.Header.Get("Retry-After") == "", fmt.Errorf("Amap returned HTTP %d", res.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(res.Body, 5<<20))
	if err != nil {
		retry, failure := amapTransportError(err)
		return nil, retry, failure
	}
	return body, false, nil
}

func amapTransportError(err error) (retry bool, failure error) {
	// HTTP transport errors contain the full query URL. Describe only the
	// failure category so neither the API key nor coordinates reach the logs.
	var dns *net.DNSError
	var network net.Error
	var certificate *tls.CertificateVerificationError
	var tlsHeader tls.RecordHeaderError
	var request *url.Error
	if errors.As(err, &request) {
		err = request.Err
	}
	switch {
	case errors.Is(err, context.Canceled):
		return false, context.Canceled
	case errors.As(err, &dns):
		if dns.IsTimeout {
			return true, errors.New("Amap DNS lookup timed out")
		}
		return !dns.IsNotFound, errors.New("Amap DNS lookup failed")
	case errors.As(err, &certificate):
		return false, errors.New("Amap TLS certificate validation failed")
	case errors.Is(err, context.DeadlineExceeded), errors.As(err, &network) && network.Timeout():
		return true, errors.New("Amap request timed out")
	case errors.As(err, &tlsHeader), strings.Contains(err.Error(), "tls:"):
		return false, errors.New("Amap TLS handshake failed")
	case errors.Is(err, syscall.ECONNREFUSED):
		return true, errors.New("Amap connection refused")
	case errors.Is(err, syscall.ENETUNREACH), errors.Is(err, syscall.EHOSTUNREACH):
		return true, errors.New("Amap network unreachable")
	case errors.Is(err, syscall.ECONNRESET), errors.Is(err, io.EOF), errors.Is(err, io.ErrUnexpectedEOF):
		return true, errors.New("Amap connection closed before the response completed")
	default:
		return true, errors.New("Amap transport failed")
	}
}

func (a *amapClient) address(ctx context.Context, p coordinate) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 7*time.Second)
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
