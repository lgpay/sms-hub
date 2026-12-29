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

const defaultFeishuBaseURL = "https://open.feishu.cn"

// FeishuNotifier sends SMS alerts via a Feishu self-built application.
type FeishuNotifier struct {
	cfg     model.FeishuConfig
	client  *http.Client
	cache   *TokenCache
	baseURL string
}

// NewFeishuNotifier constructs a FeishuNotifier using the shared token cache.
func NewFeishuNotifier(cfg model.FeishuConfig, client *http.Client, cache *TokenCache) *FeishuNotifier {
	if client == nil {
		client = defaultHTTPClient()
	}
	if cache == nil {
		cache = NewTokenCache()
	}
	return &FeishuNotifier{
		cfg:     cfg,
		client:  client,
		cache:   cache,
		baseURL: defaultFeishuBaseURL,
	}
}

func (f *FeishuNotifier) Type() string {
	return model.ChannelTypeFeishu
}

func (f *FeishuNotifier) cacheKey() string {
	return "feishu:" + f.cfg.AppID + ":" + auth.HashToken(f.cfg.AppSecret)
}

func (f *FeishuNotifier) fetchToken(ctx context.Context) (string, int, error) {
	endpoint := strings.TrimRight(f.baseURL, "/") + "/open-apis/auth/v3/tenant_access_token/internal"
	raw, _ := json.Marshal(map[string]string{
		"app_id":     f.cfg.AppID,
		"app_secret": f.cfg.AppSecret,
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(raw))
	if err != nil {
		return "", 0, err
	}
	req.Header.Set("Content-Type", "application/json; charset=utf-8")

	resp, err := f.client.Do(req)
	if err != nil {
		return "", 0, err
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
	if err != nil {
		return "", 0, err
	}
	var out struct {
		Code              int    `json:"code"`
		Msg               string `json:"msg"`
		TenantAccessToken string `json:"tenant_access_token"`
		Expire            int    `json:"expire"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		return "", 0, fmt.Errorf("feishu token decode error: %w", err)
	}
	if out.Code != 0 || out.TenantAccessToken == "" {
		return "", 0, fmt.Errorf("feishu token failed: code=%d msg=%s", out.Code, out.Msg)
	}
	return out.TenantAccessToken, out.Expire, nil
}

func (f *FeishuNotifier) Send(ctx context.Context, msg ForwardMessage) error {
	for attempt := 0; attempt < 2; attempt++ {
		token, err := f.cache.GetOrFetch(f.cacheKey(), func() (string, int, error) {
			return f.fetchToken(ctx)
		})
		if err != nil {
			return err
		}

		statusCode, apiCode, apiMsg, err := f.postMessage(ctx, token, msg)
		if err != nil {
			return err
		}
		if statusCode >= 200 && statusCode < 300 && apiCode == 0 {
			return nil
		}
		tokenExpired := statusCode == http.StatusUnauthorized ||
			apiCode == 99991661 || apiCode == 99991663 || apiCode == 99991664
		if tokenExpired && attempt == 0 {
			f.cache.Invalidate(f.cacheKey())
			continue
		}
		return fmt.Errorf("feishu send failed: http=%d code=%d msg=%s", statusCode, apiCode, apiMsg)
	}
	return nil
}

func (f *FeishuNotifier) postMessage(ctx context.Context, token string, msg ForwardMessage) (int, int, string, error) {
	recvType := strings.TrimSpace(f.cfg.ReceiveIDType)
	if recvType == "" {
		recvType = "open_id"
	}
	msgType := strings.ToLower(strings.TrimSpace(f.cfg.MsgType))
	if msgType != "post" {
		msgType = "interactive"
	}

	var contentObj any
	if msgType == "post" {
		contentObj = buildFeishuPost(msg)
	} else {
		contentObj = buildFeishuCard(msg)
	}
	contentBytes, err := json.Marshal(contentObj)
	if err != nil {
		return 0, 0, "", err
	}

	payload := map[string]any{
		"receive_id": f.cfg.ReceiveID,
		"msg_type":   msgType,
		"content":    string(contentBytes),
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return 0, 0, "", err
	}

	endpoint := fmt.Sprintf("%s/open-apis/im/v1/messages?receive_id_type=%s",
		strings.TrimRight(f.baseURL, "/"),
		url.QueryEscape(recvType),
	)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(raw))
	if err != nil {
		return 0, 0, "", err
	}
	req.Header.Set("Content-Type", "application/json; charset=utf-8")
	req.Header.Set("Authorization", "Bearer "+token)

	resp, err := f.client.Do(req)
	if err != nil {
		return 0, 0, "", err
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
	if err != nil {
		return resp.StatusCode, 0, "", err
	}
	var out struct {
		Code int    `json:"code"`
		Msg  string `json:"msg"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		return resp.StatusCode, -1, truncate(string(body), 200), nil
	}
	return resp.StatusCode, out.Code, out.Msg, nil
}

func buildFeishuCard(msg ForwardMessage) map[string]any {
	devName := strings.TrimSpace(msg.DeviceName)
	if devName == "" {
		devName = msg.DeviceID
	}
	title := fmt.Sprintf("收到新短信 · %s", devName)
	template := "blue"
	if msg.IsTest {
		title = fmt.Sprintf("来信 · 通道连通测试 (%s)", devName)
		template = "turquoise"
	}
	return map[string]any{
		"config": map[string]any{"wide_screen_mode": true},
		"header": map[string]any{
			"title":    map[string]any{"tag": "plain_text", "content": title},
			"template": template,
		},
		"elements": []any{
			map[string]any{
				"tag":  "div",
				"text": map[string]any{"tag": "plain_text", "content": msg.Body},
			},
			map[string]any{"tag": "hr"},
			map[string]any{
				"tag": "div",
				"fields": []any{
					map[string]any{
						"is_short": true,
						"text":     map[string]any{"tag": "lark_md", "content": "**卡槽**\n" + msg.FormatSimLabel()},
					},
					map[string]any{
						"is_short": true,
						"text":     map[string]any{"tag": "lark_md", "content": "**号码**\n" + msg.Address},
					},
					map[string]any{
						"is_short": false,
						"text":     map[string]any{"tag": "lark_md", "content": "**时间**\n" + msg.FormatTime()},
					},
				},
			},
		},
	}
}

func buildFeishuPost(msg ForwardMessage) map[string]any {
	devName := strings.TrimSpace(msg.DeviceName)
	if devName == "" {
		devName = msg.DeviceID
	}
	title := fmt.Sprintf("收到新短信 · %s", devName)
	if msg.IsTest {
		title = fmt.Sprintf("来信 · 通道连通测试 (%s)", devName)
	}
	return map[string]any{
		"zh_cn": map[string]any{
			"title": title,
			"content": []any{
				[]any{map[string]any{"tag": "text", "text": msg.Body}},
				[]any{map[string]any{"tag": "text", "text": ""}},
				[]any{map[string]any{"tag": "text", "text": "卡槽：" + msg.FormatSimLabel()}},
				[]any{map[string]any{"tag": "text", "text": "号码：" + msg.Address}},
				[]any{map[string]any{"tag": "text", "text": "时间：" + msg.FormatTime()}},
			},
		},
	}
}
