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

	// Simulate hello reporting dual SIMs.
	_, err = st.UpdateDeviceHello(ctx, dev.ID, model.HelloPayload{
		Model:          "MI 9",
		AndroidVersion: "16",
		AppVersion:     "0.1.0",
		BatteryLevel:   88,
		IsCharging:     true,
		Sims: []model.SimInfo{
			{Slot: 1, SubID: 1, Carrier: "中国电信"},
			{Slot: 2, SubID: 2, Carrier: "CMHK"},
		},
	})
	if err != nil {
		t.Fatalf("UpdateDeviceHello: %v", err)
	}

	// Admin sets custom aliases.
	dev, err = st.UpdateDeviceConfig(ctx, dev.ID, nil, nil, map[int]string{1: "主号电信", 2: "香港副卡"})
	if err != nil {
		t.Fatalf("UpdateDeviceConfig: %v", err)
	}

	// Subsequent heartbeat preserves custom SIM aliases.
	dev, err = st.UpdateDeviceHeartbeat(ctx, dev.ID, model.HeartbeatPayload{
		BatteryLevel: 87,
		IsCharging:   false,
		Sims: []model.SimInfo{
			{Slot: 1, SubID: 1, Carrier: "中国电信"},
			{Slot: 2, SubID: 2, Carrier: "CMHK"},
		},
	})
	if err != nil {
		t.Fatalf("UpdateDeviceHeartbeat: %v", err)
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
