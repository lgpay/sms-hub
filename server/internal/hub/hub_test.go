package hub

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/lgpay/sms-hub/server/internal/auth"
	"github.com/lgpay/sms-hub/server/internal/events"
	"github.com/lgpay/sms-hub/server/internal/model"
	"github.com/lgpay/sms-hub/server/internal/store"
)

type spyForwarder struct {
	mu   sync.Mutex
	msgs []model.Message
}

func (s *spyForwarder) DispatchMessage(_ context.Context, _ model.Device, msg model.Message) {
	s.mu.Lock()
	s.msgs = append(s.msgs, msg)
	s.mu.Unlock()
}

func (s *spyForwarder) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.msgs)
}

func setupHubTest(t *testing.T) (*store.Store, *Hub, *spyForwarder, *httptest.Server) {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "hub.db"))
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	fwd := &spyForwarder{}
	ev := events.NewBroker()
	h := New(st, fwd, ev)
	h.pingPeriod = 200 * time.Millisecond
	h.pongWait = 2 * time.Second

	mux := http.NewServeMux()
	mux.HandleFunc("GET /ws/device", h.ServeWS)
	ts := httptest.NewServer(mux)
	t.Cleanup(ts.Close)
	return st, h, fwd, ts
}

func wsURL(httpURL string) string {
	return "ws" + strings.TrimPrefix(httpURL, "http") + "/ws/device"
}

func TestHubAuthRejectsQueryAndInvalidTokens(t *testing.T) {
	st, _, _, ts := setupHubTest(t)
	tok := "dev_validtoken123"
	_, err := st.CreateDevice(context.Background(), "MI 9", auth.HashToken(tok))
	if err != nil {
		t.Fatalf("CreateDevice: %v", err)
	}

	// Token in query string must be rejected.
	_, resp, err := websocket.DefaultDialer.Dial(wsURL(ts.URL)+"?token="+tok, nil)
	if err == nil {
		t.Fatal("expected WS dial with query token to fail")
	}
	if resp != nil && resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401, got %d", resp.StatusCode)
	}

	// Wrong bearer token must be rejected.
	hdr := http.Header{"Authorization": []string{"Bearer dev_wrong"}}
	_, resp2, err := websocket.DefaultDialer.Dial(wsURL(ts.URL), hdr)
	if err == nil || (resp2 != nil && resp2.StatusCode != http.StatusUnauthorized) {
		t.Fatalf("expected 401 for wrong token, resp=%v err=%v", resp2, err)
	}
}

func TestHubProtocolEndToEnd(t *testing.T) {
	st, h, fwd, ts := setupHubTest(t)
	ctx := context.Background()
	tok := "dev_mi9token"
	dev, err := st.CreateDevice(ctx, "MI 9", auth.HashToken(tok))
	if err != nil {
		t.Fatalf("CreateDevice: %v", err)
	}

	hdr := http.Header{"Authorization": []string{"Bearer " + tok}}
	conn, _, err := websocket.DefaultDialer.Dial(wsURL(ts.URL), hdr)
	if err != nil {
		t.Fatalf("WS dial failed: %v", err)
	}
	defer conn.Close()

	// 1. Send hello + verify ack and online status.
	sendWS := func(envType, id string, payload any) {
		t.Helper()
		pb, _ := json.Marshal(payload)
		env := model.WSEnvelope{Type: envType, ID: id, TS: time.Now().UnixMilli(), Payload: pb}
		if err := conn.WriteJSON(env); err != nil {
			t.Fatalf("WriteJSON %s: %v", envType, err)
		}
	}

	sendWS("hello", "hello-1", model.HelloPayload{
		Model:          "Xiaomi MI 9",
		AndroidVersion: "16",
		AppVersion:     "0.1.0",
		BatteryLevel:   91,
		IsCharging:     true,
		Sims: []model.SimInfo{
			{Slot: 1, SubID: 1, Carrier: "中国电信"},
			{Slot: 2, SubID: 2, Carrier: "CMHK"},
		},
	})

	var ack model.WSEnvelope
	if err := conn.ReadJSON(&ack); err != nil {
		t.Fatalf("read hello ack: %v", err)
	}
	if ack.Type != "ack" || ack.ID != "hello-1" {
		t.Fatalf("unexpected hello ack: %+v", ack)
	}
	if !h.IsOnline(dev.ID) {
		t.Fatal("expected device online after hello")
	}

	// 2. Send duplicate sms_received -> both get ack, forwarder invoked only once.
	smsPayload := model.SMSReceivedPayload{
		ClientMsgID: "msg-dup-1",
		Slot:        1,
		SubID:       1,
		Carrier:     "中国电信",
		Address:     "10001",
		Body:        "您的验证码是 884210",
		ReceivedAt:  1796605600000,
	}
	sendWS("sms_received", "env-1", smsPayload)
	if err := conn.ReadJSON(&ack); err != nil || ack.ID != "env-1" {
		t.Fatalf("read sms ack 1: %+v err=%v", ack, err)
	}
	sendWS("sms_received", "env-2", smsPayload)
	if err := conn.ReadJSON(&ack); err != nil || ack.ID != "env-2" {
		t.Fatalf("read sms ack 2: %+v err=%v", ack, err)
	}
	if fwd.count() != 1 {
		t.Fatalf("expected forwarder called once for duplicate SMS, got %d", fwd.count())
	}

	// 3. Downlink sync_sms -> uplink sync_sms_result (must NOT trigger forwarder).
	syncCh := make(chan string, 1)
	go func() {
		reqID, err := h.SyncSMS(ctx, dev.ID, 50, "all")
		if err != nil {
			t.Errorf("SyncSMS: %v", err)
			return
		}
		syncCh <- reqID
	}()

	var cmdEnv model.WSEnvelope
	if err := conn.ReadJSON(&cmdEnv); err != nil {
		t.Fatalf("read sync_sms cmd: %v", err)
	}
	if cmdEnv.Type != "sync_sms" {
		t.Fatalf("expected sync_sms command, got %s", cmdEnv.Type)
	}
	syncID := <-syncCh

	sendWS("sync_sms_result", "sync-res-1", model.SyncSMSResultPayload{
		SyncID: syncID,
		Messages: []model.SyncSMSItem{
			{
				ClientMsgID: "hist-1",
				Direction:   "in",
				Slot:        2,
				Carrier:     "CMHK",
				Address:     "CMHK",
				Body:        "Welcome to Hong Kong",
				ReceivedAt:  1796605000000,
			},
		},
	})
	if err := conn.ReadJSON(&ack); err != nil || ack.ID != "sync-res-1" {
		t.Fatalf("read sync ack: %+v err=%v", ack, err)
	}
	if fwd.count() != 1 {
		t.Fatalf("sync_sms_result must not trigger live forwarding, got count=%d", fwd.count())
	}

	// 4. Downlink send_sms -> device replies send_sms_result -> SendSMS returns "sent".
	type sendRes struct {
		msg *model.Message
		err error
	}
	resCh := make(chan sendRes, 1)
	go func() {
		m, err := h.SendSMS(ctx, dev.ID, 1, "10086", "CXLL", 5*time.Second)
		resCh <- sendRes{m, err}
	}()

	if err := conn.ReadJSON(&cmdEnv); err != nil || cmdEnv.Type != "send_sms" {
		t.Fatalf("expected send_sms cmd, got %+v err=%v", cmdEnv, err)
	}
	var sendCmd model.SendSMSCommand
	_ = json.Unmarshal(cmdEnv.Payload, &sendCmd)
	if sendCmd.Slot != 1 || sendCmd.To != "10086" || sendCmd.Text != "CXLL" {
		t.Fatalf("unexpected sendCmd: %+v", sendCmd)
	}

	sendWS("send_sms_result", "res-1", model.SendSMSResultPayload{
		TaskID: sendCmd.TaskID,
		Status: "sent",
		SentAt: 1796605605000,
	})
	if err := conn.ReadJSON(&ack); err != nil || ack.ID != "res-1" {
		t.Fatalf("read send_sms_result ack: %+v err=%v", ack, err)
	}

	gotSend := <-resCh
	if gotSend.err != nil || gotSend.msg == nil || gotSend.msg.Status != "sent" {
		t.Fatalf("SendSMS expected sent, got msg=%+v err=%v", gotSend.msg, gotSend.err)
	}
}
