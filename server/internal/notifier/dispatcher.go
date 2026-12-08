package notifier

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"sync"
	"time"

	"github.com/lgpay/sms-hub/server/internal/auth"
	"github.com/lgpay/sms-hub/server/internal/events"
	"github.com/lgpay/sms-hub/server/internal/model"
	"github.com/lgpay/sms-hub/server/internal/store"
)

// Dispatcher asynchronously delivers inbound SMS messages across matching channels with retries.
type Dispatcher struct {
	store       *store.Store
	events      *events.Broker
	httpClient  *http.Client
	tokenCache  *TokenCache
	retryDelays []time.Duration
	sem         chan struct{}
	wg          sync.WaitGroup
}

// NewDispatcher constructs a Dispatcher with bounded concurrency and retry backoff.
func NewDispatcher(st *store.Store, ev *events.Broker) *Dispatcher {
	return &Dispatcher{
		store:       st,
		events:      ev,
		httpClient:  defaultHTTPClient(),
		tokenCache:  NewTokenCache(),
		retryDelays: []time.Duration{1 * time.Second, 3 * time.Second},
		sem:         make(chan struct{}, 16),
	}
}

// BuildNotifier instantiates the concrete Notifier for a persisted Channel configuration.
func (d *Dispatcher) BuildNotifier(ch model.Channel) (Notifier, error) {
	switch ch.Type {
	case model.ChannelTypeWeCom:
		var cfg model.WeComConfig
		if err := json.Unmarshal(ch.Config, &cfg); err != nil {
			return nil, fmt.Errorf("parse wecom config: %w", err)
		}
		return NewWeComNotifier(cfg, d.httpClient, d.tokenCache), nil
	case model.ChannelTypeFeishu:
		var cfg model.FeishuConfig
		if err := json.Unmarshal(ch.Config, &cfg); err != nil {
			return nil, fmt.Errorf("parse feishu config: %w", err)
		}
		return NewFeishuNotifier(cfg, d.httpClient, d.tokenCache), nil
	case model.ChannelTypeWebhook:
		var cfg model.WebhookConfig
		if err := json.Unmarshal(ch.Config, &cfg); err != nil {
			return nil, fmt.Errorf("parse webhook config: %w", err)
		}
		return NewWebhookNotifier(cfg, d.httpClient), nil
	default:
		return nil, fmt.Errorf("unknown channel type: %s", ch.Type)
	}
}

// DispatchMessage schedules non-blocking concurrent forwarding to all enabled channels matching dev.ID.
func (d *Dispatcher) DispatchMessage(_ context.Context, dev model.Device, msg model.Message) {
	channels, err := d.store.ListMatchingEnabledChannels(context.Background(), dev.ID)
	if err != nil {
		log.Printf("list matching channels failed: %v", err)
		return
	}
	if len(channels) == 0 {
		return
	}

	simAlias := msg.SimAlias
	if simAlias == "" {
		for _, s := range dev.Sims {
			if s.Slot == msg.Slot && s.Alias != "" {
				simAlias = s.Alias
				break
			}
		}
	}

	fwdMsg := ForwardMessage{
		MessageID:  msg.ID,
		DeviceID:   dev.ID,
		DeviceName: dev.Name,
		Slot:       msg.Slot,
		SimAlias:   simAlias,
		Carrier:    msg.Carrier,
		Address:    msg.Address,
		Body:       msg.Body,
		MsgTime:    msg.MsgTime,
		IsTest:     false,
	}

	for _, ch := range channels {
		if !ch.Filter.Matches(msg.Address, msg.Body) {
			continue
		}
		ch := ch
		d.wg.Add(1)
		go func() {
			defer d.wg.Done()
			d.sem <- struct{}{}
			defer func() { <-d.sem }()
			_, _ = d.deliverWithRetry(context.Background(), ch, fwdMsg, true)
		}()
	}
}

// TestChannel sends a synchronous test notification on ch and records a forward_logs entry.
func (d *Dispatcher) TestChannel(ctx context.Context, ch model.Channel) (*model.ForwardLog, error) {
	sample := ForwardMessage{
		MessageID:  "",
		DeviceID:   "test-device",
		DeviceName: "测试设备 (sms-hub)",
		Slot:       1,
		SimAlias:   "主号测试",
		Carrier:    "中国电信",
		Address:    "10001",
		Body:       "【sms-hub】这是一条转发通道测试消息，验证码 123456。",
		MsgTime:    time.Now().UnixMilli(),
		IsTest:     true,
	}
	return d.deliverWithRetry(ctx, ch, sample, false)
}

// Wait blocks until all in-flight async deliveries complete (helpful in tests and graceful shutdown).
func (d *Dispatcher) Wait() {
	d.wg.Wait()
}

func (d *Dispatcher) deliverWithRetry(ctx context.Context, ch model.Channel, msg ForwardMessage, allowRetry bool) (*model.ForwardLog, error) {
	n, err := d.BuildNotifier(ch)
	if err != nil {
		return d.recordLog(ch, msg.MessageID, "failed", err.Error()), err
	}

	attempts := 1
	if allowRetry {
		attempts += len(d.retryDelays)
	}

	var lastErr error
	for i := 0; i < attempts; i++ {
		if i > 0 {
			delay := d.retryDelays[i-1]
			timer := time.NewTimer(delay)
			select {
			case <-ctx.Done():
				timer.Stop()
				lastErr = ctx.Err()
				return d.recordLog(ch, msg.MessageID, "failed", lastErr.Error()), lastErr
			case <-timer.C:
			}
		}

		reqCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
		lastErr = n.Send(reqCtx, msg)
		cancel()
		if lastErr == nil {
			return d.recordLog(ch, msg.MessageID, "success", "ok"), nil
		}
	}

	return d.recordLog(ch, msg.MessageID, "failed", lastErr.Error()), lastErr
}

func (d *Dispatcher) recordLog(ch model.Channel, msgID, status, respText string) *model.ForwardLog {
	entry := &model.ForwardLog{
		ID:          auth.NewUUID(),
		MessageID:   msgID,
		ChannelID:   ch.ID,
		ChannelName: ch.Name,
		ChannelType: ch.Type,
		Status:      status,
		Response:    truncate(respText, 500),
		CreatedAt:   time.Now().UnixMilli(),
	}
	if err := d.store.InsertForwardLog(context.Background(), entry); err != nil {
		log.Printf("insert forward log failed (channel=%s): %v", ch.ID, err)
	}
	if d.events != nil {
		d.events.Publish("forward.logged", entry)
	}
	return entry
}
