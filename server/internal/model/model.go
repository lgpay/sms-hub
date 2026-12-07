package model

import (
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
)

// SimInfo describes a SIM slot reported by an Android device plus optional server-side alias.
type SimInfo struct {
	Slot    int    `json:"slot"`
	SubID   int    `json:"sub_id"`
	Carrier string `json:"carrier"`
	Number  string `json:"number"`
	Alias   string `json:"alias,omitempty"`
}

// DisplayName returns the custom alias if set, otherwise carrier, otherwise fallback slot name.
func (s SimInfo) DisplayName() string {
	if strings.TrimSpace(s.Alias) != "" {
		return strings.TrimSpace(s.Alias)
	}
	if strings.TrimSpace(s.Carrier) != "" {
		return strings.TrimSpace(s.Carrier)
	}
	if s.Slot > 0 {
		return fmt.Sprintf("SIM%d", s.Slot)
	}
	return "SIM"
}

// AdminUser represents an administrator account.
type AdminUser struct {
	ID           string `json:"id"`
	Username     string `json:"username"`
	PasswordHash string `json:"-"`
	CreatedAt    int64  `json:"created_at"`
}

// Device represents a connected or registered Android device.
type Device struct {
	ID             string    `json:"id"`
	Name           string    `json:"name"`
	TokenHash      string    `json:"-"`
	Enabled        bool      `json:"enabled"`
	Model          string    `json:"model"`
	AndroidVersion string    `json:"android_version"`
	AppVersion     string    `json:"app_version"`
	BatteryLevel   int       `json:"battery_level"`
	IsCharging     bool      `json:"is_charging"`
	Sims           []SimInfo `json:"sims"`
	Online         bool      `json:"online"`
	LastSeenAt     int64     `json:"last_seen_at"`
	CreatedAt      int64     `json:"created_at"`
}

// Message represents an inbound or outbound SMS record.
type Message struct {
	ID          string `json:"id"`
	DeviceID    string `json:"device_id"`
	DeviceName  string `json:"device_name,omitempty"`
	SimAlias    string `json:"sim_alias,omitempty"`
	ClientMsgID string `json:"client_msg_id,omitempty"`
	Direction   string `json:"direction"`
	Slot        int    `json:"slot"`
	Carrier     string `json:"carrier"`
	Address     string `json:"address"`
	Body        string `json:"body"`
	Status      string `json:"status"`
	ErrorMsg    string `json:"error_msg,omitempty"`
	MsgTime     int64  `json:"msg_time"`
	CreatedAt   int64  `json:"created_at"`
}

// MessageFilter specifies query filters for listing messages.
type MessageFilter struct {
	DeviceID  string
	Slot      int
	Direction string
	Address   string
	Query     string
	Limit     int
	Offset    int
}

// DeviceScope represents either "all" or a list of device IDs.
type DeviceScope struct {
	All       bool
	DeviceIDs []string
}

// MarshalJSON encodes DeviceScope as "all" or a JSON array of device IDs.
func (d DeviceScope) MarshalJSON() ([]byte, error) {
	if d.All {
		return json.Marshal("all")
	}
	ids := d.DeviceIDs
	if ids == nil {
		ids = []string{}
	}
	return json.Marshal(ids)
}

// UnmarshalJSON decodes either "all" or a JSON array of device IDs.
func (d *DeviceScope) UnmarshalJSON(data []byte) error {
	trimmed := strings.TrimSpace(string(data))
	if trimmed == "" || trimmed == "null" {
		d.All = true
		d.DeviceIDs = nil
		return nil
	}
	var s string
	if err := json.Unmarshal(data, &s); err == nil {
		if strings.EqualFold(strings.TrimSpace(s), "all") || strings.TrimSpace(s) == "" {
			d.All = true
			d.DeviceIDs = nil
			return nil
		}
		d.All = false
		d.DeviceIDs = []string{strings.TrimSpace(s)}
		return nil
	}
	var ids []string
	if err := json.Unmarshal(data, &ids); err != nil {
		return fmt.Errorf("device_scope must be \"all\" or array of device IDs: %w", err)
	}
	cleaned := make([]string, 0, len(ids))
	for _, id := range ids {
		id = strings.TrimSpace(id)
		if id != "" && !slices.Contains(cleaned, id) {
			cleaned = append(cleaned, id)
		}
	}
	d.All = false
	d.DeviceIDs = cleaned
	return nil
}

// Matches returns true if the channel scope applies to deviceID.
func (d DeviceScope) Matches(deviceID string) bool {
	if d.All {
		return true
	}
	return slices.Contains(d.DeviceIDs, deviceID)
}

// String returns the canonical JSON string persisted in SQLite.
func (d DeviceScope) String() string {
	b, _ := d.MarshalJSON()
	return string(b)
}

// ParseDeviceScope parses a stored device_scope string ("all" or JSON array).
func ParseDeviceScope(raw string) DeviceScope {
	raw = strings.TrimSpace(raw)
	if raw == "" || strings.EqualFold(raw, "all") {
		return DeviceScope{All: true}
	}
	var scope DeviceScope
	if err := json.Unmarshal([]byte(raw), &scope); err != nil {
		return DeviceScope{All: true}
	}
	return scope
}

const (
	ChannelTypeWeCom   = "wecom_app"
	ChannelTypeFeishu  = "feishu_app"
	ChannelTypeWebhook = "webhook"

	SecretMask = "********"
)

// FlexInt64 accepts both JSON numbers and numeric strings (e.g. WeCom agent_id).
type FlexInt64 int64

func (f *FlexInt64) UnmarshalJSON(data []byte) error {
	trimmed := strings.TrimSpace(string(data))
	if trimmed == "" || trimmed == "null" {
		*f = 0
		return nil
	}
	if strings.HasPrefix(trimmed, "\"") {
		var s string
		if err := json.Unmarshal(data, &s); err != nil {
			return err
		}
		s = strings.TrimSpace(s)
		if s == "" {
			*f = 0
			return nil
		}
		v, err := strconv.ParseInt(s, 10, 64)
		if err != nil {
			return err
		}
		*f = FlexInt64(v)
		return nil
	}
	var v int64
	if err := json.Unmarshal(data, &v); err != nil {
		return err
	}
	*f = FlexInt64(v)
	return nil
}

// WeComConfig holds configuration for a WeCom self-built application channel.
type WeComConfig struct {
	CorpID     string    `json:"corp_id"`
	CorpSecret string    `json:"corp_secret"`
	AgentID    FlexInt64 `json:"agent_id"`
	ToUser     string    `json:"to_user"`
	MsgType    string    `json:"msg_type"`
}

// FeishuConfig holds configuration for a Feishu self-built application channel.
type FeishuConfig struct {
	AppID         string `json:"app_id"`
	AppSecret     string `json:"app_secret"`
	ReceiveIDType string `json:"receive_id_type"`
	ReceiveID     string `json:"receive_id"`
	MsgType       string `json:"msg_type"`
}

// WebhookConfig holds configuration for a generic HTTP webhook channel.
type WebhookConfig struct {
	URL     string            `json:"url"`
	Secret  string            `json:"secret"`
	Headers map[string]string `json:"headers,omitempty"`
}

// Channel represents a forwarding destination configuration.
type Channel struct {
	ID          string          `json:"id"`
	Name        string          `json:"name"`
	Type        string          `json:"type"`
	Enabled     bool            `json:"enabled"`
	DeviceScope DeviceScope     `json:"device_scope"`
	Config      json.RawMessage `json:"config"`
	CreatedAt   int64           `json:"created_at"`
	UpdatedAt   int64           `json:"updated_at"`
}

// Redacted returns a copy of the channel with secret fields masked.
func (c Channel) Redacted() Channel {
	out := c
	switch c.Type {
	case ChannelTypeWeCom:
		var cfg WeComConfig
		if err := json.Unmarshal(c.Config, &cfg); err == nil {
			if cfg.CorpSecret != "" {
				cfg.CorpSecret = SecretMask
			}
			if b, err := json.Marshal(cfg); err == nil {
				out.Config = b
			}
		}
	case ChannelTypeFeishu:
		var cfg FeishuConfig
		if err := json.Unmarshal(c.Config, &cfg); err == nil {
			if cfg.AppSecret != "" {
				cfg.AppSecret = SecretMask
			}
			if b, err := json.Marshal(cfg); err == nil {
				out.Config = b
			}
		}
	case ChannelTypeWebhook:
		var cfg WebhookConfig
		if err := json.Unmarshal(c.Config, &cfg); err == nil {
			if cfg.Secret != "" {
				cfg.Secret = SecretMask
			}
			if b, err := json.Marshal(cfg); err == nil {
				out.Config = b
			}
		}
	}
	return out
}

// ForwardLog records an attempted delivery to a channel.
type ForwardLog struct {
	ID          string `json:"id"`
	MessageID   string `json:"message_id"`
	ChannelID   string `json:"channel_id"`
	ChannelName string `json:"channel_name,omitempty"`
	ChannelType string `json:"channel_type,omitempty"`
	Status      string `json:"status"`
	Response    string `json:"response"`
	CreatedAt   int64  `json:"created_at"`
}

// APIKey represents an external REST API key.
type APIKey struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	KeyPrefix  string `json:"key_prefix"`
	KeyHash    string `json:"-"`
	Enabled    bool   `json:"enabled"`
	LastUsedAt int64  `json:"last_used_at"`
	CreatedAt  int64  `json:"created_at"`
}

// WSEnvelope is the standard bidirectional JSON envelope over /ws/device.
type WSEnvelope struct {
	Type    string          `json:"type"`
	ID      string          `json:"id"`
	TS      int64           `json:"ts"`
	Payload json.RawMessage `json:"payload"`
}

// HelloPayload is sent by the Android client immediately after WS connection opens.
type HelloPayload struct {
	Model          string    `json:"model"`
	AndroidVersion string    `json:"android_version"`
	AppVersion     string    `json:"app_version"`
	BatteryLevel   int       `json:"battery_level"`
	IsCharging     bool      `json:"is_charging"`
	Sims           []SimInfo `json:"sims"`
}

// HeartbeatPayload is sent periodically by the Android client.
type HeartbeatPayload struct {
	BatteryLevel int       `json:"battery_level"`
	IsCharging   bool      `json:"is_charging"`
	Sims         []SimInfo `json:"sims"`
}

// SMSReceivedPayload is sent by the Android client for real-time or buffered inbound SMS.
type SMSReceivedPayload struct {
	ClientMsgID string `json:"client_msg_id"`
	Slot        int    `json:"slot"`
	SubID       int    `json:"sub_id"`
	Carrier     string `json:"carrier"`
	Address     string `json:"address"`
	Body        string `json:"body"`
	ReceivedAt  int64  `json:"received_at"`
}

// SendSMSResultPayload is sent by the Android client after attempting outbound SMS.
type SendSMSResultPayload struct {
	TaskID string `json:"task_id"`
	Status string `json:"status"` // "sent" or "failed"
	Error  string `json:"error"`
	SentAt int64  `json:"sent_at"`
}

// SyncSMSItem represents one historical SMS record reported by sync_sms_result.
type SyncSMSItem struct {
	ClientMsgID string `json:"client_msg_id"`
	Direction   string `json:"direction"`
	Slot        int    `json:"slot"`
	SubID       int    `json:"sub_id"`
	Carrier     string `json:"carrier"`
	Address     string `json:"address"`
	Body        string `json:"body"`
	ReceivedAt  int64  `json:"received_at"`
	MsgTime     int64  `json:"msg_time"`
}

// SyncSMSResultPayload is sent by the Android client in response to sync_sms.
type SyncSMSResultPayload struct {
	SyncID   string        `json:"sync_id"`
	Messages []SyncSMSItem `json:"messages"`
}

// SendSMSCommand is pushed from server to Android client.
type SendSMSCommand struct {
	TaskID string `json:"task_id"`
	Slot   int    `json:"slot"`
	To     string `json:"to"`
	Text   string `json:"text"`
}

// SyncSMSCommand is pushed from server to Android client.
type SyncSMSCommand struct {
	Limit int    `json:"limit"`
	Box   string `json:"box"`
}
