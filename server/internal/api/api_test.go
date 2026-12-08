package api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/lgpay/sms-hub/server/internal/config"
	"github.com/lgpay/sms-hub/server/internal/events"
	"github.com/lgpay/sms-hub/server/internal/ingest"
	"github.com/lgpay/sms-hub/server/internal/model"
	"github.com/lgpay/sms-hub/server/internal/store"
)

type stubDispatcher struct{}

func (stubDispatcher) TestChannel(ctx context.Context, ch model.Channel) (*model.ForwardLog, error) {
	return &model.ForwardLog{
		ID:        "log-1",
		ChannelID: ch.ID,
		Status:    "success",
		Response:  "ok",
	}, nil
}

func setupAPITest(t *testing.T) (*Server, *httptest.Server) {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "api.db"))
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	if _, _, err := st.EnsureAdminUser(context.Background(), "admin", "password123"); err != nil {
		t.Fatalf("EnsureAdminUser: %v", err)
	}

	ev := events.NewBroker()
	ing := ingest.New(st, nil, ev)
	webFS := fstest.MapFS{
		"index.html": {Data: []byte("<html>ok</html>")},
	}
	cfg := config.Config{Port: "8787", AdminUser: "admin", CookieSecure: "auto"}
	srv := NewServer(cfg, st, ing, ev, stubDispatcher{}, webFS)
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)
	return srv, ts
}

func TestAuthIsolationRateLimitAndCRUD(t *testing.T) {
	_, ts := setupAPITest(t)

	// 1. Login rate limit after 10 bad attempts.
	for i := 0; i < 10; i++ {
		resp, err := http.Post(ts.URL+"/api/auth/login", "application/json", strings.NewReader(`{"username":"admin","password":"bad"}`))
		if err != nil {
			t.Fatalf("login request failed: %v", err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("expected 401 on bad login %d, got %d", i, resp.StatusCode)
		}
	}
	resp429, err := http.Post(ts.URL+"/api/auth/login", "application/json", strings.NewReader(`{"username":"admin","password":"password123"}`))
	if err != nil {
		t.Fatalf("429 check failed: %v", err)
	}
	_ = resp429.Body.Close()
	if resp429.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("expected 429 on 11th attempt, got %d", resp429.StatusCode)
	}

	// Login from another IP header (resetting by using fresh client IP via X-Real-IP since loopback test peer).
	loginReq, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/auth/login", strings.NewReader(`{"username":"admin","password":"password123"}`))
	loginReq.Header.Set("Content-Type", "application/json")
	loginReq.Header.Set("X-Real-IP", "198.51.100.22")
	loginResp, err := http.DefaultClient.Do(loginReq)
	if err != nil {
		t.Fatalf("valid login failed: %v", err)
	}
	defer loginResp.Body.Close()
	if loginResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 on valid login, got %d", loginResp.StatusCode)
	}

	var sessionCookie *http.Cookie
	for _, c := range loginResp.Cookies() {
		if c.Name == "smshub_session" {
			sessionCookie = c
		}
	}
	if sessionCookie == nil || !sessionCookie.HttpOnly || sessionCookie.SameSite != http.SameSiteStrictMode {
		t.Fatalf("expected HttpOnly SameSite=Strict session cookie, got %+v", sessionCookie)
	}

	// 2. Admin creates a device and an API key.
	doAdmin := func(method, path string, body any) *http.Response {
		var buf bytes.Buffer
		if body != nil {
			_ = json.NewEncoder(&buf).Encode(body)
		}
		req, _ := http.NewRequest(method, ts.URL+path, &buf)
		req.Header.Set("Content-Type", "application/json")
		req.AddCookie(sessionCookie)
		r, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("%s %s failed: %v", method, path, err)
		}
		return r
	}

	devResp := doAdmin(http.MethodPost, "/api/admin/devices", map[string]any{"name": "MI 9"})
	var devBody struct {
		Device model.Device `json:"device"`
		Token  string       `json:"token"`
	}
	_ = json.NewDecoder(devResp.Body).Decode(&devBody)
	_ = devResp.Body.Close()
	if devResp.StatusCode != http.StatusCreated || !strings.HasPrefix(devBody.Token, "dev_") {
		t.Fatalf("create device failed: code=%d body=%+v", devResp.StatusCode, devBody)
	}

	keyResp := doAdmin(http.MethodPost, "/api/admin/api-keys", map[string]any{"name": "Ext"})
	var keyBody struct {
		APIKey model.APIKey `json:"api_key"`
		Key    string       `json:"key"`
	}
	_ = json.NewDecoder(keyResp.Body).Decode(&keyBody)
	_ = keyResp.Body.Close()
	if keyResp.StatusCode != http.StatusCreated || !strings.HasPrefix(keyBody.Key, "sk_") {
		t.Fatalf("create api key failed: code=%d body=%+v", keyResp.StatusCode, keyBody)
	}

	// 3. Verify strict isolation:
	// - Session cookie must NOT access /api/v1/*
	v1WithCookie := doAdmin(http.MethodGet, "/api/v1/devices", nil)
	_ = v1WithCookie.Body.Close()
	if v1WithCookie.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 when using session cookie on /api/v1/devices, got %d", v1WithCookie.StatusCode)
	}
	// - Device token must NOT access /api/v1/* or /api/admin/*
	for _, p := range []string{"/api/v1/devices", "/api/admin/devices"} {
		req, _ := http.NewRequest(http.MethodGet, ts.URL+p, nil)
		req.Header.Set("Authorization", "Bearer "+devBody.Token)
		r, _ := http.DefaultClient.Do(req)
		_ = r.Body.Close()
		if r.StatusCode != http.StatusUnauthorized {
			t.Fatalf("expected 401 when using device token on %s, got %d", p, r.StatusCode)
		}
	}
	// - API key must NOT access /api/admin/*
	adminWithKeyReq, _ := http.NewRequest(http.MethodGet, ts.URL+"/api/admin/devices", nil)
	adminWithKeyReq.Header.Set("Authorization", "Bearer "+keyBody.Key)
	rAdminKey, _ := http.DefaultClient.Do(adminWithKeyReq)
	_ = rAdminKey.Body.Close()
	if rAdminKey.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 when using API key on /api/admin/devices, got %d", rAdminKey.StatusCode)
	}

	// - API key CAN access /api/v1/devices
	v1Req, _ := http.NewRequest(http.MethodGet, ts.URL+"/api/v1/devices", nil)
	v1Req.Header.Set("Authorization", "Bearer "+keyBody.Key)
	v1Resp, _ := http.DefaultClient.Do(v1Req)
	_ = v1Resp.Body.Close()
	if v1Resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 on /api/v1/devices with API key, got %d", v1Resp.StatusCode)
	}

	// 4. Channel create + update preserves secret when blank.
	chCreate := doAdmin(http.MethodPost, "/api/admin/channels", map[string]any{
		"name":         "Hook",
		"type":         "webhook",
		"device_scope": "all",
		"config": map[string]any{
			"url":    "https://example.com/hook",
			"secret": "real-hmac-secret",
		},
	})
	var chBody struct {
		Channel model.Channel `json:"channel"`
	}
	_ = json.NewDecoder(chCreate.Body).Decode(&chBody)
	_ = chCreate.Body.Close()
	if chCreate.StatusCode != http.StatusCreated {
		t.Fatalf("create channel failed: %d", chCreate.StatusCode)
	}
	var wcfg model.WebhookConfig
	_ = json.Unmarshal(chBody.Channel.Config, &wcfg)
	if wcfg.Secret != model.SecretMask {
		t.Fatalf("expected masked secret in response, got %q", wcfg.Secret)
	}

	// Update leaving secret blank retains real secret.
	chUpdate := doAdmin(http.MethodPut, "/api/admin/channels/"+chBody.Channel.ID, map[string]any{
		"name": "Hook Renamed",
		"config": map[string]any{
			"url":    "https://example.com/hook2",
			"secret": "",
		},
	})
	var chUpdated struct {
		Channel model.Channel `json:"channel"`
	}
	_ = json.NewDecoder(chUpdate.Body).Decode(&chUpdated)
	_ = chUpdate.Body.Close()
	if chUpdate.StatusCode != http.StatusOK {
		t.Fatalf("update channel failed: %d", chUpdate.StatusCode)
	}
	_ = json.Unmarshal(chUpdated.Channel.Config, &wcfg)
	if wcfg.Secret != model.SecretMask || wcfg.URL != "https://example.com/hook2" {
		t.Fatalf("expected retained masked secret and updated url, got %+v", wcfg)
	}

	// 5. Device HTTP push endpoints (/api/device/*): isolated to Device Token only.
	for _, p := range []string{"/api/device/ping", "/api/device/sms", "/api/device/sync"} {
		cookieReq, _ := http.NewRequest(http.MethodPost, ts.URL+p, strings.NewReader(`{}`))
		cookieReq.Header.Set("Content-Type", "application/json")
		cookieReq.AddCookie(sessionCookie)
		rc, _ := http.DefaultClient.Do(cookieReq)
		_ = rc.Body.Close()
		if rc.StatusCode != http.StatusUnauthorized {
			t.Fatalf("expected 401 when using admin cookie on %s, got %d", p, rc.StatusCode)
		}

		keyOnlyReq, _ := http.NewRequest(http.MethodPost, ts.URL+p, strings.NewReader(`{}`))
		keyOnlyReq.Header.Set("Content-Type", "application/json")
		keyOnlyReq.Header.Set("Authorization", "Bearer "+keyBody.Key)
		rk, _ := http.DefaultClient.Do(keyOnlyReq)
		_ = rk.Body.Close()
		if rk.StatusCode != http.StatusUnauthorized {
			t.Fatalf("expected 401 when using API key on %s, got %d", p, rk.StatusCode)
		}
	}

	doDevice := func(path string, body any) *http.Response {
		var buf bytes.Buffer
		_ = json.NewEncoder(&buf).Encode(body)
		req, _ := http.NewRequest(http.MethodPost, ts.URL+path, &buf)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+devBody.Token)
		r, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("device %s failed: %v", path, err)
		}
		return r
	}

	pingResp := doDevice("/api/device/ping", model.DeviceInfoPayload{
		Model:          "Xiaomi MI 9",
		AndroidVersion: "16",
		AppVersion:     "0.3.0",
		Sims:           []model.SimInfo{{Slot: 1, SubID: 1, Carrier: "中国电信"}},
	})
	_ = pingResp.Body.Close()
	if pingResp.StatusCode != http.StatusOK {
		t.Fatalf("device ping failed: %d", pingResp.StatusCode)
	}

	smsBody := model.SMSReceivedPayload{
		ClientMsgID: "http-push-1",
		Slot:        1,
		SubID:       1,
		Carrier:     "中国电信",
		Address:     "10001",
		Body:        "您的验证码是 123456",
		ReceivedAt:  1796634000000,
	}
	push1 := doDevice("/api/device/sms", smsBody)
	var push1Res struct {
		OK        bool `json:"ok"`
		Duplicate bool `json:"duplicate"`
	}
	_ = json.NewDecoder(push1.Body).Decode(&push1Res)
	_ = push1.Body.Close()
	if push1.StatusCode != http.StatusOK || !push1Res.OK || push1Res.Duplicate {
		t.Fatalf("first device sms push unexpected: code=%d res=%+v", push1.StatusCode, push1Res)
	}

	push2 := doDevice("/api/device/sms", smsBody)
	var push2Res struct {
		OK        bool `json:"ok"`
		Duplicate bool `json:"duplicate"`
	}
	_ = json.NewDecoder(push2.Body).Decode(&push2Res)
	_ = push2.Body.Close()
	if push2.StatusCode != http.StatusOK || !push2Res.OK || !push2Res.Duplicate {
		t.Fatalf("duplicate device sms push unexpected: code=%d res=%+v", push2.StatusCode, push2Res)
	}

	syncResp := doDevice("/api/device/sync", model.SyncSMSResultPayload{
		Messages: []model.SyncSMSItem{{
			ClientMsgID: "http-sync-1",
			Direction:   "in",
			Slot:        1,
			Address:     "10086",
			Body:        "历史同步测试",
			ReceivedAt:  1796633000000,
		}},
	})
	var syncRes struct {
		OK       bool `json:"ok"`
		Inserted int  `json:"inserted"`
	}
	_ = json.NewDecoder(syncResp.Body).Decode(&syncRes)
	_ = syncResp.Body.Close()
	if syncResp.StatusCode != http.StatusOK || !syncRes.OK || syncRes.Inserted != 1 {
		t.Fatalf("device sync unexpected: code=%d res=%+v", syncResp.StatusCode, syncRes)
	}

	// 6. iOS Shortcuts compatible push (alias keys, string slot, no client_msg_id, auto-detect model).
	iosDevResp := doAdmin(http.MethodPost, "/api/admin/devices", map[string]any{"name": "iPhone"})
	var iosDevBody struct {
		Device model.Device `json:"device"`
		Token  string       `json:"token"`
	}
	_ = json.NewDecoder(iosDevResp.Body).Decode(&iosDevBody)
	_ = iosDevResp.Body.Close()
	if iosDevResp.StatusCode != http.StatusCreated {
		t.Fatalf("create iPhone device failed: %d", iosDevResp.StatusCode)
	}

	postIos := func() (int, bool) {
		req, _ := http.NewRequest(
			http.MethodPost,
			ts.URL+"/api/device/sms",
			strings.NewReader(`{"from":"10086","content":"【测试】验证码 123456","slot":"1"}`),
		)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+iosDevBody.Token)
		req.Header.Set("User-Agent", "BackgroundShortcutRunner/1.0 CFNetwork/1490 Darwin/23.2.0")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("iOS push failed: %v", err)
		}
		defer resp.Body.Close()
		var res struct {
			OK        bool `json:"ok"`
			Duplicate bool `json:"duplicate"`
		}
		_ = json.NewDecoder(resp.Body).Decode(&res)
		return resp.StatusCode, res.Duplicate
	}
	code1, dup1 := postIos()
	if code1 != http.StatusOK || dup1 {
		t.Fatalf("first iOS push unexpected: code=%d dup=%v", code1, dup1)
	}
	code2, dup2 := postIos()
	if code2 != http.StatusOK || !dup2 {
		t.Fatalf("second iOS push should be deduplicated: code=%d dup=%v", code2, dup2)
	}

	iosListResp := doAdmin(http.MethodGet, "/api/admin/devices", nil)
	var iosList struct {
		Items []model.Device `json:"items"`
	}
	_ = json.NewDecoder(iosListResp.Body).Decode(&iosList)
	_ = iosListResp.Body.Close()
	var foundIphone bool
	for _, d := range iosList.Items {
		if d.ID == iosDevBody.Device.ID && d.Model == "iPhone (快捷指令)" {
			foundIphone = true
			break
		}
	}
	if !foundIphone {
		t.Fatalf("expected iPhone device model auto-detected, got %+v", iosList.Items)
	}

	// 6b. Recipient-based SIM slot mapping (clients without slot info, e.g. iOS Shortcuts).
	recipReq := func(body string, recipient string) {
		payload := fmt.Sprintf(`{"from":"10010","content":%q,"recipient":%q}`, body, recipient)
		req, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/device/sms", strings.NewReader(payload))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+iosDevBody.Token)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("recipient push failed: %v", err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("recipient push unexpected status %d", resp.StatusCode)
		}
	}
	recipReq("number A msg", "+86 13800001111")
	recipReq("number B msg", "13900002222")
	recipReq("number A again", "13800001111")

	// Numeric JSON address/body values (common in iOS Shortcuts quick tests) are accepted.
	numReq, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/device/sms", strings.NewReader(`{"address":234,"body":222}`))
	numReq.Header.Set("Content-Type", "application/json")
	numReq.Header.Set("Authorization", "Bearer "+iosDevBody.Token)
	numResp, err := http.DefaultClient.Do(numReq)
	if err != nil || numResp.StatusCode != http.StatusOK {
		t.Fatalf("numeric JSON push failed: err=%v resp=%+v", err, numResp)
	}
	_ = numResp.Body.Close()
	recipListResp := doAdmin(http.MethodGet, "/api/admin/devices", nil)
	var recipList struct {
		Items []model.Device `json:"items"`
	}
	_ = json.NewDecoder(recipListResp.Body).Decode(&recipList)
	_ = recipListResp.Body.Close()
	for _, d := range recipList.Items {
		if d.ID == iosDevBody.Device.ID {
			if len(d.Sims) != 2 || d.Sims[0].Slot != 1 || d.Sims[1].Slot != 2 {
				t.Fatalf("expected 2 auto-registered recipient slots, got %+v", d.Sims)
			}
		}
	}

	// 7. System retention settings & channel filter persistence via Admin API.
	getSetResp := doAdmin(http.MethodGet, "/api/admin/settings", nil)
	var settingsBody struct {
		MaxRetainedMessages int `json:"max_retained_messages"`
	}
	_ = json.NewDecoder(getSetResp.Body).Decode(&settingsBody)
	_ = getSetResp.Body.Close()
	if getSetResp.StatusCode != http.StatusOK || settingsBody.MaxRetainedMessages != model.DefaultMaxRetainedMessages {
		t.Fatalf("GET /api/admin/settings unexpected: code=%d body=%+v", getSetResp.StatusCode, settingsBody)
	}

	putSetResp := doAdmin(http.MethodPut, "/api/admin/settings", map[string]any{"max_retained_messages": 2})
	var putSetBody struct {
		MaxRetainedMessages int `json:"max_retained_messages"`
		Pruned              int `json:"pruned"`
	}
	_ = json.NewDecoder(putSetResp.Body).Decode(&putSetBody)
	_ = putSetResp.Body.Close()
	if putSetResp.StatusCode != http.StatusOK || putSetBody.MaxRetainedMessages != 2 || putSetBody.Pruned < 1 {
		t.Fatalf("PUT /api/admin/settings unexpected: code=%d body=%+v", putSetResp.StatusCode, putSetBody)
	}

	chFilterResp := doAdmin(http.MethodPost, "/api/admin/channels", map[string]any{
		"name":         "Filtered Hook",
		"type":         "webhook",
		"device_scope": "all",
		"filter": map[string]any{
			"only_otp":         true,
			"exclude_keywords": []string{"退订"},
		},
		"config": map[string]any{
			"url": "https://example.com/filtered",
		},
	})
	var chFilterBody struct {
		Channel model.Channel `json:"channel"`
	}
	_ = json.NewDecoder(chFilterResp.Body).Decode(&chFilterBody)
	_ = chFilterResp.Body.Close()
	if chFilterResp.StatusCode != http.StatusCreated || !chFilterBody.Channel.Filter.OnlyOTP || len(chFilterBody.Channel.Filter.ExcludeKeywords) != 1 {
		t.Fatalf("create filtered channel unexpected: code=%d ch=%+v", chFilterResp.StatusCode, chFilterBody.Channel)
	}

	// 8. Admin single and batch message deletion.
	_ = doAdmin(http.MethodPut, "/api/admin/settings", map[string]any{"max_retained_messages": 100}).Body.Close()
	for _, cid := range []string{"del-1", "del-2", "keep-3"} {
		r := doDevice("/api/device/sms", model.SMSReceivedPayload{
			ClientMsgID: cid,
			Slot:        1,
			Address:     "10086",
			Body:        "delete test " + cid,
			ReceivedAt:  1796635000000,
		})
		_ = r.Body.Close()
	}
	listMsgResp := doAdmin(http.MethodGet, "/api/admin/messages?limit=10", nil)
	var listMsgBody struct {
		Items []model.Message `json:"items"`
	}
	_ = json.NewDecoder(listMsgResp.Body).Decode(&listMsgBody)
	_ = listMsgResp.Body.Close()
	if len(listMsgBody.Items) < 3 {
		t.Fatalf("expected at least 3 messages before delete, got %d", len(listMsgBody.Items))
	}

	singleDel := doAdmin(http.MethodDelete, "/api/admin/messages/"+listMsgBody.Items[0].ID, nil)
	_ = singleDel.Body.Close()
	if singleDel.StatusCode != http.StatusOK {
		t.Fatalf("DELETE /api/admin/messages/{id} failed: %d", singleDel.StatusCode)
	}

	batchDel := doAdmin(http.MethodPost, "/api/admin/messages/batch-delete", map[string]any{
		"ids": []string{listMsgBody.Items[1].ID},
	})
	var batchDelBody struct {
		OK      bool `json:"ok"`
		Deleted int  `json:"deleted"`
	}
	_ = json.NewDecoder(batchDel.Body).Decode(&batchDelBody)
	_ = batchDel.Body.Close()
	if batchDel.StatusCode != http.StatusOK || !batchDelBody.OK || batchDelBody.Deleted != 1 {
		t.Fatalf("POST /api/admin/messages/batch-delete unexpected: code=%d body=%+v", batchDel.StatusCode, batchDelBody)
	}
}
