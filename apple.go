package main

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"log"
	"net/http"
	"os"
	"regexp"
	"sync"
	"time"
)

type appleDevice struct {
	ID, Token string
	Car       int
	Enable    bool
	Until     time.Time
}

var installationID = regexp.MustCompile("^[a-fA-F0-9-]{36}$")

func appleRegister(w http.ResponseWriter, r *http.Request, c config) {
	var d appleDevice
	if json.NewDecoder(http.MaxBytesReader(nil, r.Body, 2048)).Decode(&d) != nil || !installationID.MatchString(d.ID) {
		w.WriteHeader(400)
		return
	}
	key := "apple/" + d.ID
	var err error
	if !d.Enable {
		err = removeExtra(c.store, key)
		_ = removeExtra(c.store, "activity/"+d.ID)
	} else {
		if !c.on("applePush") || d.Car <= 0 || len(c.carIDs) > 0 && !c.carIDs[d.Car] {
			w.WriteHeader(403)
			return
		}
		if token, e := hex.DecodeString(d.Token); e != nil || len(token) < 32 || len(token) > 128 {
			w.WriteHeader(400)
			return
		}
		if _, e := appleAuth(); e != nil {
			http.Error(w, "未配置有效的 APNs 签名信息", 400)
			return
		}
		d.Until = time.Now().Add(30 * 24 * time.Hour)
		err = putExtra(c.store, key, d)
	}
	if err != nil {
		w.WriteHeader(500)
		return
	}
	w.WriteHeader(204)
}

type appleCredentials struct {
	Team, KeyID, Topic string
	Sandbox            bool
	token              string
	until              time.Time
}

var authLock sync.Mutex
var appleCache appleCredentials

func appleAuth() (appleCredentials, error) {
	authLock.Lock()
	defer authLock.Unlock()
	if time.Now().Before(appleCache.until) {
		return appleCache, nil
	}
	var a appleCredentials
	config, e := os.ReadFile("/run/secrets/mile-apns.json")
	if e != nil {
		return a, e
	}
	if err := json.Unmarshal(config, &a); err != nil || a.Team == "" || a.KeyID == "" || a.Topic == "" {
		return a, fmt.Errorf("invalid APNs config")
	}
	data, e := os.ReadFile("/run/secrets/mile-apns.p8")
	if e != nil {
		return a, e
	}
	block, _ := pem.Decode(data)
	if block == nil {
		return a, fmt.Errorf("invalid key")
	}
	signed, err := appleSign(a, block.Bytes, time.Now())
	if err == nil {
		appleCache = signed
	}
	return signed, err
}

func appleSign(a appleCredentials, der []byte, at time.Time) (appleCredentials, error) {
	parsed, e := x509.ParsePKCS8PrivateKey(der)
	if e != nil {
		return a, e
	}
	key, ok := parsed.(*ecdsa.PrivateKey)
	if !ok || key.Curve != elliptic.P256() {
		return a, fmt.Errorf("need P-256")
	}
	encode := base64.RawURLEncoding.EncodeToString
	header, _ := json.Marshal(map[string]string{"alg": "ES256", "kid": a.KeyID})
	payload, _ := json.Marshal(map[string]any{"iss": a.Team, "iat": at.Unix()})
	unsigned := encode(header) + "." + encode(payload)
	h := sha256.Sum256([]byte(unsigned))
	r, s, e := ecdsa.Sign(rand.Reader, key, h[:])
	if e != nil {
		return a, e
	}
	sig := make([]byte, 64)
	r.FillBytes(sig[:32])
	s.FillBytes(sig[32:])
	a.token = unsigned + "." + encode(sig)
	a.until = at.Add(45 * time.Minute)
	return a, nil
}

var pushHTTP = &http.Client{Timeout: 6 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
var appleSlots = make(chan struct{}, 4)

// Apple delivery is independent of Feishu retries. Never send locations or links.
func sendApple(ctx context.Context, c config, n queuedNotification) {
	if !c.on("applePush") || n.Failures != 0 || !n.Requeued.IsZero() || n.CarID < 1 {
		return
	}
	devices, e := extras[appleDevice](c.store, "apple/")
	if e != nil || len(devices) == 0 {
		return
	}
	a, e := appleAuth()
	if e != nil {
		log.Print("APNs credentials unavailable")
		return
	}
	host := "https://api.push.apple.com"
	if a.Sandbox {
		host = "https://api.sandbox.push.apple.com"
	}
	title := labelFor(n.Kind)
	if title == "" {
		title = "车辆事件"
	}
	raw, _ := json.Marshal(map[string]any{"car": n.CarID, "kind": n.Kind, "day": n.At.In(c.reportZone).Format(time.DateOnly), "time": n.At.Unix(), "aps": map[string]any{"alert": map[string]string{"title": "行迹 · " + title, "body": fmt.Sprintf("车辆 #%d · %s", n.CarID, n.At.In(c.reportZone).Format("01-02 15:04"))}, "sound": "default"}})
	for _, d := range devices {
		if !d.Until.After(time.Now()) {
			_ = removeExtra(c.store, "apple/"+d.ID)
			continue
		}
		if d.Car != n.CarID {
			continue
		}
		select {
		case appleSlots <- struct{}{}:
		default:
			log.Print("APNs busy, skipped notification")
			continue
		}
		go func() {
			defer func() { <-appleSlots }()
			req, err := http.NewRequestWithContext(ctx, "POST", host+"/3/device/"+d.Token, bytes.NewReader(raw))
			if err != nil {
				return
			}
			req.Header.Set("authorization", "bearer "+a.token)
			req.Header.Set("apns-topic", a.Topic)
			req.Header.Set("apns-push-type", "alert")
			req.Header.Set("content-type", "application/json")
			res, err := pushHTTP.Do(req)
			if err != nil {
				log.Print("APNs transport error")
				return
			}
			res.Body.Close()
			if res.StatusCode != 200 {
				log.Printf("APNs response %d", res.StatusCode)
			}
		}()
	}
}
