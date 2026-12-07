package notifier

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/lgpay/sms-hub/server/internal/model"
)

// WebhookNotifier sends SMS payloads as signed JSON webhooks.
type WebhookNotifier struct {
	cfg    model.WebhookConfig
	client *http.Client
}

// NewWebhookNotifier constructs a generic HTTP webhook notifier.
func NewWebhookNotifier(cfg model.WebhookConfig, client *http.Client) *WebhookNotifier {
	if client == nil {
		client = defaultHTTPClient()
	}
	return &WebhookNotifier{
		cfg:    cfg,
		client: client,
	}
}

func (w *WebhookNotifier) Type() string {
	return model.ChannelTypeWebhook
}

func (w *WebhookNotifier) Send(ctx context.Context, msg ForwardMessage) error {
	devName := strings.TrimSpace(msg.DeviceName)
	if devName == "" {
		devName = msg.DeviceID
	}
	payload := map[string]any{
		"event":   "sms.received",
		"is_test": msg.IsTest,
		"ts":      time.Now().UnixMilli(),
		"device": map[string]any{
			"id":   msg.DeviceID,
			"name": devName,
		},
		"message": map[string]any{
			"id":        msg.MessageID,
			"slot":      msg.Slot,
			"sim_label": msg.FormatSimLabel(),
			"sim_alias": msg.SimAlias,
			"carrier":   msg.Carrier,
			"address":   msg.Address,
			"body":      msg.Body,
			"msg_time":  msg.MsgTime,
		},
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, w.cfg.URL, bytes.NewReader(raw))
	if err != nil {
		return err
	}
	for k, v := range w.cfg.Headers {
		k = strings.TrimSpace(k)
		if k != "" {
			req.Header.Set(k, v)
		}
	}
	req.Header.Set("Content-Type", "application/json; charset=utf-8")
	req.Header.Set("User-Agent", "sms-hub/1.0")
	if strings.TrimSpace(w.cfg.Secret) != "" {
		mac := hmac.New(sha256.New, []byte(w.cfg.Secret))
		_, _ = mac.Write(raw)
		req.Header.Set("X-SmsHub-Signature", "sha256="+hex.EncodeToString(mac.Sum(nil)))
	}

	resp, err := w.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("webhook http %d: %s", resp.StatusCode, truncate(string(body), 200))
	}
	return nil
}
