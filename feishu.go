package main

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"time"
)

type feishu struct {
	webhook string
	secret  string
	client  *http.Client
	images  *feishuImages
}

type feishuMessage struct {
	Timestamp string            `json:"timestamp,omitempty"`
	Sign      string            `json:"sign,omitempty"`
	Type      string            `json:"msg_type"`
	Content   map[string]string `json:"content,omitempty"`
	Card      *feishuCard       `json:"card,omitempty"`
}

func newFeishu(webhook, secret string) feishu {
	return feishu{
		webhook: webhook,
		secret:  secret,
		client: &http.Client{
			Timeout: 10 * time.Second,
			// Do not forward credentials or message contents to redirect destinations.
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}
}

func (f feishu) send(ctx context.Context, message string) error {
	return f.sendMessage(ctx, feishuMessage{Type: "text", Content: map[string]string{"text": message}})
}

func (f feishu) sendMessage(ctx context.Context, payload feishuMessage) error {
	const maxAttempts = 3
	for attempt := 1; ; attempt++ {
		retry, err := f.post(ctx, payload)
		if err == nil || !retry || attempt == maxAttempts {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Duration(attempt) * time.Second):
		}
	}
}

func (f feishu) post(ctx context.Context, payload feishuMessage) (retry bool, err error) {
	if f.secret != "" {
		payload.Timestamp = strconv.FormatInt(time.Now().Unix(), 10)
		mac := hmac.New(sha256.New, []byte(payload.Timestamp+"\n"+f.secret))
		payload.Sign = base64.StdEncoding.EncodeToString(mac.Sum(nil))
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return false, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, f.webhook, bytes.NewReader(body))
	if err != nil {
		return false, fmt.Errorf("cannot construct Feishu webhook request")
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := f.client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return false, ctx.Err()
		}
		// The wrapped transport error can contain the full, credential-bearing URL.
		return true, fmt.Errorf("Feishu webhook connection failed")
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500,
			fmt.Errorf("Feishu webhook returned HTTP %d", resp.StatusCode)
	}
	var result struct {
		Code       *int `json:"code"`
		StatusCode *int `json:"StatusCode"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&result); err != nil {
		return false, fmt.Errorf("Feishu webhook returned invalid JSON")
	}
	code := result.Code
	if code == nil {
		code = result.StatusCode
	}
	if code == nil {
		return false, fmt.Errorf("Feishu webhook returned no status code")
	}
	if *code != 0 {
		return *code == 11232, fmt.Errorf("Feishu webhook rejected the message (code %d)", *code)
	}
	return false, nil
}
