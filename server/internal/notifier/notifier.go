package notifier

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"
)

// Notifier defines the unified channel delivery interface.
type Notifier interface {
	Type() string
	Send(ctx context.Context, msg ForwardMessage) error
}

// ForwardMessage contains normalized SMS and device metadata for channel rendering.
type ForwardMessage struct {
	MessageID  string `json:"message_id"`
	DeviceID   string `json:"device_id"`
	DeviceName string `json:"device_name"`
	Slot       int    `json:"slot"`
	SimAlias   string `json:"sim_alias"`
	Carrier    string `json:"carrier"`
	Address    string `json:"address"`
	Body       string `json:"body"`
	MsgTime    int64  `json:"msg_time"`
	IsTest     bool   `json:"is_test"`
}

// FormatSimLabel renders a human-friendly SIM slot + alias/carrier label.
func (m ForwardMessage) FormatSimLabel() string {
	slotPrefix := "未知卡槽"
	if m.Slot > 0 {
		slotPrefix = fmt.Sprintf("SIM%d", m.Slot)
	}
	alias := strings.TrimSpace(m.SimAlias)
	carrier := strings.TrimSpace(m.Carrier)
	switch {
	case alias != "" && carrier != "" && alias != carrier:
		return fmt.Sprintf("%s · %s (%s)", slotPrefix, alias, carrier)
	case alias != "":
		return fmt.Sprintf("%s · %s", slotPrefix, alias)
	case carrier != "":
		return fmt.Sprintf("%s · %s", slotPrefix, carrier)
	default:
		return slotPrefix
	}
}

// FormatTime returns the message timestamp formatted in local time.
func (m ForwardMessage) FormatTime() string {
	ts := m.MsgTime
	if ts <= 0 {
		ts = time.Now().UnixMilli()
	}
	return time.UnixMilli(ts).Local().Format("2006-01-02 15:04:05")
}

// FormatPlainText formats a unified notification body for text channels.
func (m ForwardMessage) FormatPlainText() string {
	title := "📩 收到新短信"
	if m.IsTest {
		title = "🔔 sms-hub 通道测试"
	}
	devName := strings.TrimSpace(m.DeviceName)
	if devName == "" {
		devName = m.DeviceID
	}
	return fmt.Sprintf(
		"%s\n设备：%s\n卡槽：%s\n号码：%s\n时间：%s\n内容：\n%s",
		title,
		devName,
		m.FormatSimLabel(),
		m.Address,
		m.FormatTime(),
		m.Body,
	)
}

type cachedToken struct {
	token     string
	expiresAt time.Time
}

// TokenCache caches short-lived OAuth/tenant access tokens with proactive 5-minute early refresh.
type TokenCache struct {
	mu      sync.Mutex
	entries map[string]cachedToken
	nowFunc func() time.Time
}

func NewTokenCache() *TokenCache {
	return &TokenCache{
		entries: make(map[string]cachedToken),
		nowFunc: time.Now,
	}
}

func (c *TokenCache) GetOrFetch(key string, fetch func() (token string, expiresInSec int, err error)) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	now := c.nowFunc()
	if entry, ok := c.entries[key]; ok && entry.token != "" && now.Before(entry.expiresAt) {
		return entry.token, nil
	}

	token, expiresIn, err := fetch()
	if err != nil {
		return "", err
	}
	if expiresIn <= 0 {
		expiresIn = 7200
	}
	lead := 300
	if expiresIn <= lead {
		lead = expiresIn / 2
	}
	c.entries[key] = cachedToken{
		token:     token,
		expiresAt: now.Add(time.Duration(expiresIn-lead) * time.Second),
	}
	return token, nil
}

func (c *TokenCache) Invalidate(key string) {
	c.mu.Lock()
	delete(c.entries, key)
	c.mu.Unlock()
}

func defaultHTTPClient() *http.Client {
	return &http.Client{Timeout: 10 * time.Second}
}

func truncate(s string, max int) string {
	s = strings.TrimSpace(s)
	if len(s) <= max {
		return s
	}
	return s[:max] + "..."
}
