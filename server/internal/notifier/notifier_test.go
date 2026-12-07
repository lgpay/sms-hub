package notifier

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/lgpay/sms-hub/server/internal/events"
	"github.com/lgpay/sms-hub/server/internal/model"
	"github.com/lgpay/sms-hub/server/internal/store"
)

func TestWeComTokenCacheAnd40014Retry(t *testing.T) {
	var tokenHits atomic.Int32
	var sendHits atomic.Int32
	var lastMsg map[string]any

	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/cgi-bin/gettoken":
			n := tokenHits.Add(1)
			tok := "tok-first"
			if n >= 2 {
				tok = "tok-refreshed"
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"errcode":      0,
				"errmsg":       "ok",
				"access_token": tok,
				"expires_in":   7200,
			})
		case "/cgi-bin/message/send":
			sendHits.Add(1)
			tok := r.URL.Query().Get("access_token")
			if tok == "tok-first" {
				_ = json.NewEncoder(w).Encode(map[string]any{
					"errcode": 40014,
					"errmsg":  "invalid access_token",
				})
				return
			}
			_ = json.NewDecoder(r.Body).Decode(&lastMsg)
			_ = json.NewEncoder(w).Encode(map[string]any{"errcode": 0, "errmsg": "ok"})
		default:
			http.NotFound(w, r)
		}
	}))
	defer ts.Close()

	cache := NewTokenCache()
	wn := NewWeComNotifier(model.WeComConfig{
		CorpID:     "corp1",
		CorpSecret: "sec1",
		AgentID:    1000002,
		ToUser:     "@all",
		MsgType:    "text",
	}, ts.Client(), cache)
	wn.baseURL = ts.URL

	msg := ForwardMessage{
		MessageID:  "m1",
		DeviceID:   "d1",
		DeviceName: "MI 9",
		Slot:       1,
		SimAlias:   "主号",
		Carrier:    "中国电信",
		Address:    "10001",
		Body:       "验证码 998877",
		MsgTime:    1796605600000,
	}
	if err := wn.Send(context.Background(), msg); err != nil {
		t.Fatalf("first Send failed: %v", err)
	}
	// Second Send must reuse cached refreshed token without calling gettoken again.
	if err := wn.Send(context.Background(), msg); err != nil {
		t.Fatalf("second Send failed: %v", err)
	}
	if tokenHits.Load() != 2 {
		t.Fatalf("expected exactly 2 gettoken calls (initial + 40014 refresh), got %d", tokenHits.Load())
	}
	if sendHits.Load() != 3 {
		t.Fatalf("expected 3 send hits (40014 retry + second send), got %d", sendHits.Load())
	}
	if lastMsg["msgtype"] != "text" {
		t.Fatalf("expected text msgtype, got %v", lastMsg["msgtype"])
	}
}

func TestFeishuTokenCacheAndInteractiveCard(t *testing.T) {
	var tokenHits atomic.Int32
	var receivedAuth string
	var receivedBody map[string]any

	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/open-apis/auth/v3/tenant_access_token/internal":
			n := tokenHits.Add(1)
			tok := "t-1"
			if n > 1 {
				tok = "t-2"
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code":                0,
				"msg":                 "ok",
				"tenant_access_token": tok,
				"expire":              7200,
			})
		case "/open-apis/im/v1/messages":
			receivedAuth = r.Header.Get("Authorization")
			if receivedAuth == "Bearer t-1" {
				_ = json.NewEncoder(w).Encode(map[string]any{"code": 99991663, "msg": "token expired"})
				return
			}
			_ = json.NewDecoder(r.Body).Decode(&receivedBody)
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "msg": "success"})
		default:
			http.NotFound(w, r)
		}
	}))
	defer ts.Close()

	fn := NewFeishuNotifier(model.FeishuConfig{
		AppID:         "cli_123",
		AppSecret:     "sec_123",
		ReceiveIDType: "open_id",
		ReceiveID:     "ou_abc",
		MsgType:       "interactive",
	}, ts.Client(), NewTokenCache())
	fn.baseURL = ts.URL

	err := fn.Send(context.Background(), ForwardMessage{
		DeviceID:   "d1",
		DeviceName: "MI 9",
		Slot:       2,
		Carrier:    "CMHK",
		Address:    "10086",
		Body:       "Hello",
		MsgTime:    1796605600000,
	})
	if err != nil {
		t.Fatalf("Feishu Send failed: %v", err)
	}
	if receivedAuth != "Bearer t-2" {
		t.Fatalf("expected refreshed Bearer t-2, got %q", receivedAuth)
	}
	if receivedBody["msg_type"] != "interactive" || receivedBody["receive_id"] != "ou_abc" {
		t.Fatalf("unexpected feishu payload: %+v", receivedBody)
	}
}

func TestWebhookSignatureAndDispatcherRetries(t *testing.T) {
	var attempts atomic.Int32
	var gotSig string
	var gotHeader string
	var gotBody []byte

	secret := "my-webhook-secret"
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := attempts.Add(1)
		if n == 1 {
			http.Error(w, "temporary error", http.StatusBadGateway)
			return
		}
		gotSig = r.Header.Get("X-SmsHub-Signature")
		gotHeader = r.Header.Get("X-Custom")
		gotBody, _ = io.ReadAll(r.Body)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("accepted"))
	}))
	defer ts.Close()

	st, err := store.Open(filepath.Join(t.TempDir(), "disp.db"))
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	defer st.Close()

	ctx := context.Background()
	dev, err := st.CreateDevice(ctx, "MI 9", "hash1")
	if err != nil {
		t.Fatalf("CreateDevice: %v", err)
	}
	otherDev, _ := st.CreateDevice(ctx, "Other", "hash2")

	cfgRaw, _ := json.Marshal(model.WebhookConfig{
		URL:     ts.URL,
		Secret:  secret,
		Headers: map[string]string{"X-Custom": "hello-hook"},
	})
	ch, err := st.CreateChannel(ctx, &model.Channel{
		Name:        "Scoped Webhook",
		Type:        model.ChannelTypeWebhook,
		Enabled:     true,
		DeviceScope: model.DeviceScope{All: false, DeviceIDs: []string{dev.ID}},
		Config:      cfgRaw,
	})
	if err != nil {
		t.Fatalf("CreateChannel: %v", err)
	}

	disp := NewDispatcher(st, events.NewBroker())
	disp.retryDelays = []time.Duration{10 * time.Millisecond, 10 * time.Millisecond}

	// Out-of-scope device must NOT trigger delivery.
	disp.DispatchMessage(ctx, *otherDev, model.Message{ID: "ignored", DeviceID: otherDev.ID, Address: "1", Body: "x"})
	disp.Wait()
	if attempts.Load() != 0 {
		t.Fatalf("expected 0 webhook hits for out-of-scope device, got %d", attempts.Load())
	}

	// In-scope device requires real message row for foreign key on forward_logs.
	msg := model.Message{
		ID:          "msg-1",
		DeviceID:    dev.ID,
		ClientMsgID: "c-1",
		Direction:   "in",
		Slot:        1,
		Carrier:     "中国电信",
		Address:     "10001",
		Body:        "OTP 445566",
		Status:      "received",
		MsgTime:     1796605600000,
	}
	if _, err := st.InsertMessageIdempotent(ctx, &msg); err != nil {
		t.Fatalf("InsertMessageIdempotent: %v", err)
	}

	disp.DispatchMessage(ctx, *dev, msg)
	disp.Wait()

	if attempts.Load() != 2 {
		t.Fatalf("expected 2 attempts (1 initial failure + 1 retry success), got %d", attempts.Load())
	}
	if gotHeader != "hello-hook" {
		t.Fatalf("expected X-Custom header preserved, got %q", gotHeader)
	}

	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write(gotBody)
	expectedSig := "sha256=" + hex.EncodeToString(mac.Sum(nil))
	if gotSig != expectedSig {
		t.Fatalf("HMAC signature mismatch: got %q want %q", gotSig, expectedSig)
	}

	logs, err := st.ListForwardLogs(ctx, ch.ID, 10)
	if err != nil || len(logs) != 1 || logs[0].Status != "success" {
		t.Fatalf("expected 1 success forward log, got %+v err=%v", logs, err)
	}

	// TestChannel succeeds and writes a forward_log with empty message_id.
	testLog, err := disp.TestChannel(ctx, *ch)
	if err != nil || testLog.Status != "success" {
		t.Fatalf("TestChannel failed: log=%+v err=%v", testLog, err)
	}
	logs2, err := st.ListForwardLogs(ctx, ch.ID, 10)
	if err != nil || len(logs2) != 2 {
		t.Fatalf("expected 2 forward logs after TestChannel, got %d err=%v", len(logs2), err)
	}
}
