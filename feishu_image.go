package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"time"
)

type feishuImages struct {
	cache               *routeImageCache
	baseURL, id, secret string
	client              *http.Client
	token               string
	expiresAt           time.Time
}

func (f *feishuImages) upload(ctx context.Context, image []byte) (string, error) {
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	if err := form.WriteField("image_type", "message"); err != nil {
		return "", err
	}
	file, err := form.CreateFormFile("image", "route.png")
	if err != nil {
		return "", err
	}
	if _, err := file.Write(image); err != nil {
		return "", err
	}
	if err := form.Close(); err != nil {
		return "", err
	}

	for attempt := 0; attempt < 2; attempt++ {
		if err := f.ensureToken(ctx); err != nil {
			return "", err
		}
		var result struct {
			Code int `json:"code"`
			Data struct {
				ImageKey string `json:"image_key"`
			} `json:"data"`
		}
		status, err := f.call(ctx, "/open-apis/im/v1/images", form.FormDataContentType(), body.Bytes(), f.token, &result)
		if status == http.StatusUnauthorized || result.Code == 99991663 || result.Code == 99991668 || result.Code == 20013 {
			f.token = ""
			if attempt == 0 {
				continue
			}
		}
		if err != nil {
			return "", err
		}
		if result.Code != 0 || result.Data.ImageKey == "" {
			return "", fmt.Errorf("Feishu image upload failed (code %d)", result.Code)
		}
		return result.Data.ImageKey, nil
	}
	panic("unreachable Feishu upload retry")
}

func (f *feishuImages) ensureToken(ctx context.Context) error {
	if f.token != "" && time.Now().Before(f.expiresAt) {
		return nil
	}
	var token struct {
		Code   int    `json:"code"`
		Token  string `json:"tenant_access_token"`
		Expire int    `json:"expire"`
	}
	body, err := json.Marshal(map[string]string{"app_id": f.id, "app_secret": f.secret})
	if err != nil {
		return err
	}
	if _, err := f.call(ctx, "/open-apis/auth/v3/tenant_access_token/internal", "application/json", body, "", &token); err != nil {
		return err
	}
	if token.Code != 0 || token.Token == "" || token.Expire <= 0 {
		return fmt.Errorf("Feishu app token request failed (code %d)", token.Code)
	}
	f.token = token.Token
	f.expiresAt = time.Now().Add(time.Duration(max(0, token.Expire-60)) * time.Second)
	return nil
}

func (f *feishuImages) call(ctx context.Context, endpoint, contentType string, body []byte, bearer string, result any) (int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, f.baseURL+endpoint, bytes.NewReader(body))
	if err != nil {
		return 0, fmt.Errorf("cannot construct Feishu app request")
	}
	req.Header.Set("Content-Type", contentType)
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	res, err := f.client.Do(req)
	if err != nil {
		return 0, fmt.Errorf("Feishu app request failed")
	}
	defer res.Body.Close()
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return res.StatusCode, fmt.Errorf("Feishu app API returned HTTP %d", res.StatusCode)
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, 64<<10)).Decode(result); err != nil {
		return res.StatusCode, fmt.Errorf("Feishu app API returned invalid JSON")
	}
	return res.StatusCode, nil
}
