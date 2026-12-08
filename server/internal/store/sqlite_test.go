package store

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/lgpay/sms-hub/server/internal/auth"
	"github.com/lgpay/sms-hub/server/internal/model"
)

func openTestStore(t *testing.T) *Store {
	t.Helper()
	dbPath := filepath.Join(t.TempDir(), "test.db")
	st, err := Open(dbPath)
	if err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

func TestStoreAdminAndSessions(t *testing.T) {
	st := openTestStore(t)
	ctx := context.Background()

	var mode string
	if err := st.db.QueryRow(`PRAGMA journal_mode;`).Scan(&mode); err != nil {
		t.Fatalf("query journal_mode: %v", err)
	}
	if mode != "wal" {
		t.Fatalf("expected wal journal_mode, got %q", mode)
	}

	gen, created, err := st.EnsureAdminUser(ctx, "admin", "secret123")
	if err != nil || !created || gen != "" {
		t.Fatalf("EnsureAdminUser unexpected: gen=%q created=%v err=%v", gen, created, err)
	}
	// Idempotent second call.
	_, created2, err := st.EnsureAdminUser(ctx, "admin", "other")
	if err != nil || created2 {
		t.Fatalf("second EnsureAdminUser unexpected: created=%v err=%v", created2, err)
	}

	u, err := st.GetAdminByUsername(ctx, "admin")
	if err != nil {
		t.Fatalf("GetAdminByUsername failed: %v", err)
	}
	if !auth.VerifyPassword(u.PasswordHash, "secret123") {
		t.Fatal("stored admin password hash mismatch")
	}

	s1 := auth.HashToken("sess_1")
	s2 := auth.HashToken("sess_2")
	if err := st.CreateSession(ctx, u.ID, s1, 4000000000000); err != nil {
		t.Fatalf("CreateSession s1: %v", err)
	}
	if err := st.CreateSession(ctx, u.ID, s2, 4000000000000); err != nil {
		t.Fatalf("CreateSession s2: %v", err)
	}
	gotU, err := st.GetSessionUser(ctx, s1)
	if err != nil || gotU.ID != u.ID {
		t.Fatalf("GetSessionUser s1 failed: %v", err)
	}

	newHash, _ := auth.HashPassword("newpass123")
	if err := st.UpdateAdminPassword(ctx, u.ID, newHash, s1); err != nil {
		t.Fatalf("UpdateAdminPassword failed: %v", err)
	}
	if _, err := st.GetSessionUser(ctx, s1); err != nil {
		t.Fatalf("expected kept session s1 to remain valid: %v", err)
	}
	if _, err := st.GetSessionUser(ctx, s2); err == nil {
		t.Fatal("expected other session s2 to be revoked on password change")
	}
}

func TestStoreDevicesSimAliasAndIdempotentMessages(t *testing.T) {
	st := openTestStore(t)
	ctx := context.Background()

	dev, err := st.CreateDevice(ctx, "Xiaomi 9", auth.HashToken("dev_tok_1"))
	if err != nil {
		t.Fatalf("CreateDevice: %v", err)
	}

	// Simulate ping reporting dual SIMs.
	_, err = st.UpdateDeviceMetadata(ctx, dev.ID, model.DeviceInfoPayload{
		Model:          "MI 9",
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

	// Admin sets custom aliases.
	dev, err = st.UpdateDeviceConfig(ctx, dev.ID, nil, nil, map[int]string{1: "主号电信", 2: "香港副卡"})
	if err != nil {
		t.Fatalf("UpdateDeviceConfig: %v", err)
	}

	// Subsequent metadata update preserves custom SIM aliases.
	dev, err = st.UpdateDeviceMetadata(ctx, dev.ID, model.DeviceInfoPayload{
		Sims: []model.SimInfo{
			{Slot: 1, SubID: 1, Carrier: "中国电信"},
			{Slot: 2, SubID: 2, Carrier: "CMHK"},
		},
	})
	if err != nil {
		t.Fatalf("UpdateDeviceMetadata 2: %v", err)
	}
	if len(dev.Sims) != 2 || dev.Sims[0].Alias != "主号电信" || dev.Sims[1].Alias != "香港副卡" {
		t.Fatalf("expected SIM aliases preserved, got %+v", dev.Sims)
	}

	// Idempotent message insert.
	m1 := model.Message{
		DeviceID:    dev.ID,
		ClientMsgID: "dedup-1",
		Direction:   "in",
		Slot:        1,
		Carrier:     "中国电信",
		Address:     "10001",
		Body:        "验证码 654321",
		Status:      "received",
		MsgTime:     1700000001000,
	}
	ins1, err := st.InsertMessageIdempotent(ctx, &m1)
	if err != nil || !ins1 {
		t.Fatalf("first InsertMessageIdempotent: ins=%v err=%v", ins1, err)
	}
	m2 := m1
	m2.ID = ""
	ins2, err := st.InsertMessageIdempotent(ctx, &m2)
	if err != nil || ins2 {
		t.Fatalf("duplicate InsertMessageIdempotent should not insert: ins=%v err=%v", ins2, err)
	}

	// Batch sync insert with overlap + new row.
	count, err := st.InsertMessageBatchIdempotent(ctx, []model.Message{
		m1,
		{
			DeviceID:    dev.ID,
			ClientMsgID: "sync-2",
			Direction:   "out",
			Slot:        2,
			Carrier:     "CMHK",
			Address:     "10086",
			Body:        "CXLL",
			Status:      "sent",
			MsgTime:     1700000002000,
		},
	})
	if err != nil || count != 1 {
		t.Fatalf("InsertMessageBatchIdempotent expected 1 new row, got count=%d err=%v", count, err)
	}

	items, total, err := st.ListMessages(ctx, model.MessageFilter{DeviceID: dev.ID, Query: "654321"})
	if err != nil || total != 1 || len(items) != 1 || items[0].SimAlias != "主号电信" {
		t.Fatalf("ListMessages unexpected: total=%d items=%+v err=%v", total, items, err)
	}
}

func TestStoreChannelsAndAPIKeys(t *testing.T) {
	st := openTestStore(t)
	ctx := context.Background()

	cfgBytes, _ := json.Marshal(model.WebhookConfig{URL: "https://example.com/hook", Secret: "topsecret"})
	ch, err := st.CreateChannel(ctx, &model.Channel{
		Name:        "My Hook",
		Type:        model.ChannelTypeWebhook,
		Enabled:     true,
		DeviceScope: model.DeviceScope{All: false, DeviceIDs: []string{"dev-a"}},
		Config:      cfgBytes,
	})
	if err != nil {
		t.Fatalf("CreateChannel: %v", err)
	}

	matched, err := st.ListMatchingEnabledChannels(ctx, "dev-a")
	if err != nil || len(matched) != 1 {
		t.Fatalf("expected 1 matched channel for dev-a, got %d err=%v", len(matched), err)
	}
	unmatched, err := st.ListMatchingEnabledChannels(ctx, "dev-b")
	if err != nil || len(unmatched) != 0 {
		t.Fatalf("expected 0 matched channels for dev-b, got %d err=%v", len(unmatched), err)
	}

	redacted := ch.Redacted()
	var wcfg model.WebhookConfig
	_ = json.Unmarshal(redacted.Config, &wcfg)
	if wcfg.Secret != model.SecretMask {
		t.Fatalf("expected masked secret %q, got %q", model.SecretMask, wcfg.Secret)
	}

	rawKey := "sk_test1234567890"
	k, err := st.CreateAPIKey(ctx, "CI", rawKey[:10], auth.HashToken(rawKey))
	if err != nil {
		t.Fatalf("CreateAPIKey: %v", err)
	}
	found, err := st.GetAPIKeyByHash(ctx, auth.HashToken(rawKey))
	if err != nil || found.ID != k.ID || found.LastUsedAt == 0 {
		t.Fatalf("GetAPIKeyByHash unexpected: found=%+v err=%v", found, err)
	}
}

func TestStoreChannelFilterAndRetention(t *testing.T) {
	st := openTestStore(t)
	ctx := context.Background()

	defLimit, err := st.GetMaxRetainedMessages(ctx)
	if err != nil || defLimit != model.DefaultMaxRetainedMessages {
		t.Fatalf("expected default retention %d, got %d err=%v", model.DefaultMaxRetainedMessages, defLimit, err)
	}

	cfgBytes, _ := json.Marshal(model.WebhookConfig{URL: "https://example.com/hook"})
	ch, err := st.CreateChannel(ctx, &model.Channel{
		Name:        "OTP Filter",
		Type:        model.ChannelTypeWebhook,
		Enabled:     true,
		DeviceScope: model.DeviceScope{All: true},
		Filter: model.ChannelFilter{
			OnlyOTP:         true,
			IncludeKeywords: []string{" 银行 ", "银行", "验证码"},
			ExcludeKeywords: []string{"退订"},
			IncludeSenders:  []string{"10086"},
			ExcludeSenders:  []string{"1069"},
		},
		Config: cfgBytes,
	})
	if err != nil {
		t.Fatalf("CreateChannel with filter: %v", err)
	}
	if !ch.Filter.OnlyOTP || len(ch.Filter.IncludeKeywords) != 2 || len(ch.Filter.ExcludeSenders) != 1 {
		t.Fatalf("unexpected filter roundtrip: %+v", ch.Filter)
	}

	dev, err := st.CreateDevice(ctx, "MI 9", "hash-ret")
	if err != nil {
		t.Fatalf("CreateDevice: %v", err)
	}
	for i := 1; i <= 5; i++ {
		_, err := st.InsertMessageIdempotent(ctx, &model.Message{
			DeviceID:  dev.ID,
			Direction: "in",
			Slot:      1,
			Address:   "10086",
			Body:      "msg " + string(rune('0'+i)),
			Status:    "received",
			MsgTime:   int64(1700000000000 + i*1000),
		})
		if err != nil {
			t.Fatalf("insert message %d: %v", i, err)
		}
	}

	pruned, err := st.SetMaxRetainedMessages(ctx, 2)
	if err != nil || pruned != 3 {
		t.Fatalf("SetMaxRetainedMessages(2) expected pruned=3, got %d err=%v", pruned, err)
	}
	items, total, err := st.ListMessages(ctx, model.MessageFilter{DeviceID: dev.ID, Limit: 20})
	if err != nil || total != 2 || len(items) != 2 {
		t.Fatalf("expected 2 retained messages, got total=%d len=%d err=%v", total, len(items), err)
	}
	if items[0].Body != "msg 5" || items[1].Body != "msg 4" {
		t.Fatalf("expected newest 2 messages retained, got %q, %q", items[0].Body, items[1].Body)
	}

	deleted, err := st.DeleteMessagesByIDs(ctx, []string{items[0].ID, items[0].ID, "nonexistent"})
	if err != nil || deleted != 1 {
		t.Fatalf("DeleteMessagesByIDs expected deleted=1, got %d err=%v", deleted, err)
	}
	itemsAfter, totalAfter, err := st.ListMessages(ctx, model.MessageFilter{DeviceID: dev.ID, Limit: 20})
	if err != nil || totalAfter != 1 || len(itemsAfter) != 1 || itemsAfter[0].ID != items[1].ID {
		t.Fatalf("expected only %s left after delete, got total=%d items=%+v err=%v", items[1].ID, totalAfter, itemsAfter, err)
	}
}
