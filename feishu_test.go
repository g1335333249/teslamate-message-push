package main

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestFeishuWebhook(t *testing.T) {
	const secret = "test-signing-key"
	const message = "TeslaMate · 充电结束"
	cases := []struct {
		status int
		body   string
		retry  bool
		ok     bool
	}{
		{200, `{"code":0}`, false, true},
		{200, `{"StatusCode":0}`, false, true},
		{200, `{"code":19021,"StatusCode":0}`, false, false},
		{200, `{"code":11232}`, true, false},
		{200, `{}`, false, false},
		{429, ``, true, false},
		{503, ``, true, false},
	}
	for _, tc := range cases {
		t.Run(fmt.Sprintf("%d %s", tc.status, tc.body), func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var payload feishuMessage
				if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
					t.Errorf("invalid body: %v", err)
				}
				digest := hmac.New(sha256.New, []byte(payload.Timestamp+"\n"+secret)).Sum(nil)
				if payload.Timestamp == "" || payload.Sign != base64.StdEncoding.EncodeToString(digest) {
					t.Error("missing or invalid signature")
				}
				if r.Method != "POST" || payload.Type != "text" || payload.Content["text"] != message {
					t.Errorf("unexpected message: %+v", payload)
				}
				w.WriteHeader(tc.status)
				fmt.Fprint(w, tc.body)
			}))
			defer server.Close()
			payload := feishuMessage{Type: "text", Content: map[string]string{"text": message}}
			retry, err := newFeishu(server.URL, secret).post(t.Context(), payload)
			if retry != tc.retry || (err == nil) != tc.ok {
				t.Errorf("post returned (%v, %v), want retry=%v and success=%v", retry, err, tc.retry, tc.ok)
			}
		})
	}
}
