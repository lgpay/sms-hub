package notifier

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/lgpay/sms-hub/server/internal/auth"
	"github.com/lgpay/sms-hub/server/internal/model"
)

const defaultWeComBaseURL = "https://qyapi.weixin.qq.com"

// WeComNotifier sends SMS alerts via a WeCom self-built application.
type WeComNotifier struct {
	cfg     model.WeComConfig
	client  *http.Client
	cache   *TokenCache
	baseURL string
}

// NewWeComNotifier constructs a WeComNotifier using the shared token cache.
func NewWeComNotifier(cfg model.WeComConfig, client *http.Client, cache *TokenCache) *WeComNotifier {
	if client == nil {
		client = defaultHTTPClient()
	}
	if cache == nil {
		cache = NewTokenCache()
	}
	return &WeComNotifier{
		cfg:     cfg,
		client:  client,
		cache:   cache,
		baseURL: defaultWeComBaseURL,
	}
}

func (w *WeComNotifier) Type() string {
	return model.ChannelTypeWeCom
}

func (w *WeComNotifier) cacheKey() string {
	return "wecom:" + w.cfg.CorpID + ":" + auth.HashToken(w.cfg.CorpSecret)
}

func (w *WeComNotifier) fetchToken(ctx context.Context) (string, int, error) {
	endpoint := fmt.Sprintf("%s/cgi-bin/gettoken?corpid=%s&corpsecret=%s",
		strings.TrimRight(w.baseURL, "/"),
		url.QueryEscape(w.cfg.CorpID),
		url.QueryEscape(w.cfg.CorpSecret),
	)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return "", 0, err
	}
	resp, err := w.client.Do(req)
	if err != nil {
		return "", 0, err
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
	if err != nil {
		return "", 0, err
	}
	var out struct {
		ErrCode     int    `json:"errcode"`
		ErrMsg      string `json:"errmsg"`
		AccessToken string `json:"access_token"`
		ExpiresIn   int    `json:"expires_in"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		return "", 0, fmt.Errorf("wecom gettoken decode error: %w", err)
	}
	if out.ErrCode != 0 || out.AccessToken == "" {
		return "", 0, fmt.Errorf("wecom gettoken failed: errcode=%d errmsg=%s", out.ErrCode, out.ErrMsg)
	}
	return out.AccessToken, out.ExpiresIn, nil
}

func (w *WeComNotifier) Send(ctx context.Context, msg ForwardMessage) error {
	for attempt := 0; attempt < 2; attempt++ {
		token, err := w.cache.GetOrFetch(w.cacheKey(), func() (string, int, error) {
			return w.fetchToken(ctx)
		})
		if err != nil {
			return err
		}

		errCode, errMsg, err := w.postMessage(ctx, token, msg)
		if err != nil {
			return err
		}
		if errCode == 0 {
			return nil
		}
		// Refresh once if WeCom rejects the cached access_token as invalid/expired.
		if (errCode == 40014 || errCode == 42001) && attempt == 0 {
			w.cache.Invalidate(w.cacheKey())
			continue
		}
		return fmt.Errorf("wecom send failed: errcode=%d errmsg=%s", errCode, errMsg)
	}
	return nil
}

func (w *WeComNotifier) postMessage(ctx context.Context, token string, msg ForwardMessage) (int, string, error) {
	toUser := strings.TrimSpace(w.cfg.ToUser)
	if toUser == "" {
		toUser = "@all"
	}
	msgType := strings.ToLower(strings.TrimSpace(w.cfg.MsgType))
	if msgType != "markdown" {
		msgType = "text"
	}

	payload := map[string]any{
		"touser":  toUser,
		"msgtype": msgType,
		"agentid": int64(w.cfg.AgentID),
	}
	if msgType == "markdown" {
		payload["markdown"] = map[string]string{"content": formatWeComMarkdown(msg)}
	} else {
		payload["text"] = map[string]string{"content": msg.FormatPlainText()}
	}

	raw, err := json.Marshal(payload)
	if err != nil {
		return 0, "", err
	}
	endpoint := fmt.Sprintf("%s/cgi-bin/message/send?access_token=%s",
		strings.TrimRight(w.baseURL, "/"),
		url.QueryEscape(token),
	)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(raw))
	if err != nil {
		return 0, "", err
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := w.client.Do(req)
	if err != nil {
		return 0, "", err
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
	if err != nil {
		return 0, "", err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return 0, "", fmt.Errorf("wecom http %d: %s", resp.StatusCode, truncate(string(body), 200))
	}
	var out struct {
		ErrCode int    `json:"errcode"`
		ErrMsg  string `json:"errmsg"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		return 0, "", fmt.Errorf("wecom response decode error: %w", err)
	}
	return out.ErrCode, out.ErrMsg, nil
}

func formatWeComMarkdown(msg ForwardMessage) string {
	devName := strings.TrimSpace(msg.DeviceName)
	if devName == "" {
		devName = msg.DeviceID
	}
	meta := fmt.Sprintf(
		"> 设备：**%s** | 卡槽：**%s**\n> 号码：`%s` | 时间：%s",
		devName,
		msg.FormatSimLabel(),
		msg.Address,
		msg.FormatTime(),
	)
	if msg.IsTest {
		return fmt.Sprintf("%s\n\n> 🔔 来信 · 通道连通测试\n%s", msg.Body, meta)
	}
	return fmt.Sprintf("%s\n\n%s", msg.Body, meta)
}
