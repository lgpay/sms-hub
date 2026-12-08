package ingest

import (
	"context"
	"path/filepath"
	"sync"
	"testing"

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

func TestIngestIdempotencyAndSync(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "ingest.db"))
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	defer st.Close()

	ctx := context.Background()
	dev, err := st.CreateDevice(ctx, "MI 9", auth.HashToken("dev_tok"))
	if err != nil {
		t.Fatalf("CreateDevice: %v", err)
	}
	_, err = st.UpdateDeviceMetadata(ctx, dev.ID, model.DeviceInfoPayload{
		Model:          "Xiaomi MI 9",
		AndroidVersion: "16",
		AppVersion:     "0.3.0",
		Sims: []model.SimInfo{
			{Slot: 1, SubID: 1, Carrier: "中国电信"},
			{Slot: 2, SubID: 2, Carrier: "CMHK"},
		},
	})
	if err != nil {
		t.Fatalf("UpdateDeviceMetadata: %v", err)
	}

	fwd := &spyForwarder{}
	svc := New(st, fwd, events.NewBroker())

	p := model.SMSReceivedPayload{
		ClientMsgID: "dup-id-1",
		Slot:        1,
		Address:     "10001",
		Body:        "您的验证码是 123456",
		ReceivedAt:  1796605600000,
	}
	msg1, ins1, err := svc.IngestInboundSMS(ctx, dev.ID, p)
	if err != nil || !ins1 || msg1.Carrier != "中国电信" {
		t.Fatalf("first IngestInboundSMS failed: msg=%+v ins=%v err=%v", msg1, ins1, err)
	}
	_, ins2, err := svc.IngestInboundSMS(ctx, dev.ID, p)
	if err != nil || ins2 {
		t.Fatalf("duplicate IngestInboundSMS should not insert: ins=%v err=%v", ins2, err)
	}
	if fwd.count() != 1 {
		t.Fatalf("expected forwarder called once, got %d", fwd.count())
	}

	synced, err := svc.IngestSyncedMessages(ctx, dev.ID, []model.SyncSMSItem{
		{
			ClientMsgID: "hist-1",
			Direction:   "in",
			Slot:        2,
			Address:     "CMHK",
			Body:        "Welcome",
			ReceivedAt:  1796605000000,
		},
	})
	if err != nil || synced != 1 {
		t.Fatalf("IngestSyncedMessages expected 1, got %d err=%v", synced, err)
	}
	if fwd.count() != 1 {
		t.Fatalf("sync must not trigger live forwarder, got count=%d", fwd.count())
	}

	// Empty ClientMsgID (e.g. iOS Shortcuts hitting multiple keyword rules) deduplicates within 30s.
	iosPayload := model.SMSReceivedPayload{
		Slot:    1,
		Address: "10086",
		Body:    "【中国移动】验证码 654321",
	}
	ios1, insIos1, err := svc.IngestInboundSMS(ctx, dev.ID, iosPayload)
	if err != nil || !insIos1 {
		t.Fatalf("first iOS IngestInboundSMS failed: ins=%v err=%v", insIos1, err)
	}
	ios2, insIos2, err := svc.IngestInboundSMS(ctx, dev.ID, iosPayload)
	if err != nil || insIos2 || ios2.ID != ios1.ID {
		t.Fatalf("duplicate iOS IngestInboundSMS should deduplicate: ins=%v id1=%s id2=%s err=%v", insIos2, ios1.ID, ios2.ID, err)
	}
	if fwd.count() != 2 {
		t.Fatalf("expected forwarder called twice total, got %d", fwd.count())
	}

	// Different body without ClientMsgID inserts normally.
	_, insIos3, err := svc.IngestInboundSMS(ctx, dev.ID, model.SMSReceivedPayload{
		Slot:    1,
		Address: "10086",
		Body:    "【中国移动】验证码 999888",
	})
	if err != nil || !insIos3 {
		t.Fatalf("distinct iOS message should insert: ins=%v err=%v", insIos3, err)
	}

	// EnforceMessageRetention trims oldest messages when a limit is configured.
	if _, err := st.SetMaxRetainedMessages(ctx, 2); err != nil {
		t.Fatalf("SetMaxRetainedMessages(2): %v", err)
	}
	_, insRet, err := svc.IngestInboundSMS(ctx, dev.ID, model.SMSReceivedPayload{
		ClientMsgID: "retain-newest",
		Slot:        1,
		Address:     "10086",
		Body:        "保留的最新短信",
		ReceivedAt:  1896605600000,
	})
	if err != nil || !insRet {
		t.Fatalf("IngestInboundSMS after retention failed: ins=%v err=%v", insRet, err)
	}
	items, total, err := st.ListMessages(ctx, model.MessageFilter{DeviceID: dev.ID, Limit: 10})
	if err != nil || total != 2 || len(items) != 2 {
		t.Fatalf("expected 2 messages retained after ingest, got total=%d len=%d err=%v", total, len(items), err)
	}

	// Recipient mapping reuses a pre-aliased slot with empty Number instead of creating an orphan slot.
	iosDev, err := st.CreateDevice(ctx, "iPhone", auth.HashToken("dev_ios_reuse"))
	if err != nil {
		t.Fatalf("CreateDevice ios: %v", err)
	}
	if _, err := st.UpdateDeviceConfig(ctx, iosDev.ID, nil, nil, map[int]string{1: "主卡"}); err != nil {
		t.Fatalf("UpdateDeviceConfig ios: %v", err)
	}
	msgA, _, err := svc.IngestInboundSMS(ctx, iosDev.ID, model.SMSReceivedPayload{
		Address:   "10010",
		Body:      "first number",
		Recipient: "+86 13800001111",
	})
	if err != nil || msgA.Slot != 1 || msgA.SimAlias != "主卡" {
		t.Fatalf("expected recipient to reuse pre-aliased slot 1, got slot=%d alias=%q err=%v", msgA.Slot, msgA.SimAlias, err)
	}
	msgB, _, err := svc.IngestInboundSMS(ctx, iosDev.ID, model.SMSReceivedPayload{
		Address:   "10010",
		Body:      "second number",
		Recipient: "13900002222",
	})
	if err != nil || msgB.Slot != 2 {
		t.Fatalf("expected second distinct recipient on slot 2, got slot=%d err=%v", msgB.Slot, err)
	}
}
