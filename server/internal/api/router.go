package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"net/url"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/lgpay/sms-hub/server/internal/auth"
	"github.com/lgpay/sms-hub/server/internal/config"
	"github.com/lgpay/sms-hub/server/internal/events"
	"github.com/lgpay/sms-hub/server/internal/ingest"
	"github.com/lgpay/sms-hub/server/internal/model"
	"github.com/lgpay/sms-hub/server/internal/store"
)

// ChannelDispatcher handles forwarding test messages triggered from Admin/REST APIs.
type ChannelDispatcher interface {
	TestChannel(ctx context.Context, ch model.Channel) (*model.ForwardLog, error)
}

// Server bundles all HTTP handlers for Web UI, Admin API, Public REST API, and device push endpoints.
type Server struct {
	cfg        config.Config
	store      *store.Store
	ingest     *ingest.Service
	events     *events.Broker
	dispatcher ChannelDispatcher
	limiter    *auth.LoginRateLimiter
	webFS      fs.FS
	mux        *http.ServeMux
}

// NewServer constructs the HTTP router and registers all routes.
func NewServer(cfg config.Config, st *store.Store, ing *ingest.Service, ev *events.Broker, disp ChannelDispatcher, webFS fs.FS) *Server {
	s := &Server{
		cfg:        cfg,
		store:      st,
		ingest:     ing,
		events:     ev,
		dispatcher: disp,
		limiter:    auth.NewLoginRateLimiter(10, time.Minute),
		webFS:      webFS,
		mux:        http.NewServeMux(),
	}
	s.registerRoutes()
	return s
}

// Handler returns the root http.Handler.
func (s *Server) Handler() http.Handler {
	return s.mux
}

func (s *Server) registerRoutes() {
	// Health & Push-only Device endpoints
	s.mux.HandleFunc("GET /healthz", s.handleHealthz)
	s.mux.HandleFunc("POST /api/device/ping", s.requireDevice(s.handleDevicePing))
	s.mux.HandleFunc("POST /api/device/sms", s.requireDevice(s.handleDevicePushSMS))
	s.mux.HandleFunc("POST /api/device/sync", s.requireDevice(s.handleDevicePushSync))

	// Auth endpoints
	s.mux.HandleFunc("POST /api/auth/login", s.handleLogin)
	s.mux.HandleFunc("POST /api/auth/logout", s.handleLogout)
	s.mux.HandleFunc("GET /api/auth/me", s.requireAdmin(s.handleMe))

	// Admin endpoints (session cookie auth)
	s.mux.HandleFunc("POST /api/admin/password", s.requireAdmin(s.handleChangePassword))
	s.mux.HandleFunc("GET /api/admin/events", s.requireAdmin(s.handleEvents))

	s.mux.HandleFunc("GET /api/admin/devices", s.requireAdmin(s.handleListDevices))
	s.mux.HandleFunc("POST /api/admin/devices", s.requireAdmin(s.handleCreateDevice))
	s.mux.HandleFunc("PUT /api/admin/devices/{id}", s.requireAdmin(s.handleUpdateDevice))
	s.mux.HandleFunc("POST /api/admin/devices/{id}/reset-token", s.requireAdmin(s.handleResetDeviceToken))
	s.mux.HandleFunc("DELETE /api/admin/devices/{id}", s.requireAdmin(s.handleDeleteDevice))

	s.mux.HandleFunc("GET /api/admin/messages", s.requireAdmin(s.handleListMessages))
	s.mux.HandleFunc("DELETE /api/admin/messages/{id}", s.requireAdmin(s.handleDeleteMessage))
	s.mux.HandleFunc("POST /api/admin/messages/batch-delete", s.requireAdmin(s.handleBatchDeleteMessages))

	s.mux.HandleFunc("GET /api/admin/channels", s.requireAdmin(s.handleListChannels))
	s.mux.HandleFunc("POST /api/admin/channels", s.requireAdmin(s.handleCreateChannel))
	s.mux.HandleFunc("PUT /api/admin/channels/{id}", s.requireAdmin(s.handleUpdateChannel))
	s.mux.HandleFunc("DELETE /api/admin/channels/{id}", s.requireAdmin(s.handleDeleteChannel))
	s.mux.HandleFunc("POST /api/admin/channels/{id}/test", s.requireAdmin(s.handleTestChannel))
	s.mux.HandleFunc("GET /api/admin/forward-logs", s.requireAdmin(s.handleListForwardLogs))

	s.mux.HandleFunc("GET /api/admin/api-keys", s.requireAdmin(s.handleListAPIKeys))
	s.mux.HandleFunc("POST /api/admin/api-keys", s.requireAdmin(s.handleCreateAPIKey))
	s.mux.HandleFunc("PUT /api/admin/api-keys/{id}", s.requireAdmin(s.handleUpdateAPIKey))
	s.mux.HandleFunc("DELETE /api/admin/api-keys/{id}", s.requireAdmin(s.handleDeleteAPIKey))

	s.mux.HandleFunc("GET /api/admin/settings", s.requireAdmin(s.handleGetSettings))
	s.mux.HandleFunc("PUT /api/admin/settings", s.requireAdmin(s.handleUpdateSettings))

	// Public REST API v1 (Bearer API Key auth)
	s.mux.HandleFunc("GET /api/v1/devices", s.requireAPIKey(s.handleV1ListDevices))
	s.mux.HandleFunc("GET /api/v1/messages", s.requireAPIKey(s.handleListMessages))
	s.mux.HandleFunc("GET /api/v1/channels", s.requireAPIKey(s.handleV1ListChannels))
	s.mux.HandleFunc("POST /api/v1/channels/{id}/test", s.requireAPIKey(s.handleTestChannel))

	// Unknown /api/* paths must return JSON 404 instead of SPA fallback
	s.mux.HandleFunc("/api/", func(w http.ResponseWriter, r *http.Request) {
		writeError(w, http.StatusNotFound, "api endpoint not found")
	})

	// Embedded SPA static files
	if s.webFS != nil {
		s.mux.HandleFunc("/", s.handleSPA)
	}
}

// --- Middleware & Auth Helpers ---

type ctxKey string

const (
	ctxUserKey    ctxKey = "admin_user"
	ctxSessionKey ctxKey = "session_hash"
	ctxDeviceKey  ctxKey = "device"
)

func (s *Server) requireAdmin(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		cookie, err := r.Cookie(auth.SessionCookieName)
		if err != nil || strings.TrimSpace(cookie.Value) == "" {
			writeError(w, http.StatusUnauthorized, "authentication required")
			return
		}
		tokenHash := auth.HashToken(strings.TrimSpace(cookie.Value))
		user, err := s.store.GetSessionUser(r.Context(), tokenHash)
		if err != nil {
			writeError(w, http.StatusUnauthorized, "invalid or expired session")
			return
		}
		ctx := context.WithValue(r.Context(), ctxUserKey, user)
		ctx = context.WithValue(ctx, ctxSessionKey, tokenHash)
		next(w, r.WithContext(ctx))
	}
}

func (s *Server) requireAPIKey(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		rawKey := auth.ExtractBearer(r)
		if rawKey == "" {
			writeError(w, http.StatusUnauthorized, "missing api key")
			return
		}
		key, err := s.store.GetAPIKeyByHash(r.Context(), auth.HashToken(rawKey))
		if err != nil || !key.Enabled {
			writeError(w, http.StatusUnauthorized, "invalid or disabled api key")
			return
		}
		next(w, r)
	}
}

func (s *Server) requireDevice(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		rawToken := auth.ExtractBearer(r)
		if rawToken == "" {
			writeError(w, http.StatusUnauthorized, "missing device token")
			return
		}
		dev, err := s.store.GetDeviceByTokenHash(r.Context(), auth.HashToken(rawToken))
		if err != nil || !dev.Enabled {
			writeError(w, http.StatusUnauthorized, "invalid or disabled device token")
			return
		}
		ctx := context.WithValue(r.Context(), ctxDeviceKey, dev)
		next(w, r.WithContext(ctx))
	}
}

func (s *Server) isCookieSecure(r *http.Request) bool {
	switch s.cfg.CookieSecure {
	case "true", "1", "yes":
		return true
	case "false", "0", "no":
		return false
	default:
		return r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https")
	}
}

// --- Handlers ---

func (s *Server) handleHealthz(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleDevicePing(w http.ResponseWriter, r *http.Request) {
	dev := r.Context().Value(ctxDeviceKey).(*model.Device)
	var p model.DeviceInfoPayload
	if r.ContentLength != 0 {
		if err := decodeJSON(r, &p); err != nil {
			writeError(w, http.StatusBadRequest, "invalid json payload")
			return
		}
	}
	updated, err := s.store.UpdateDeviceMetadata(r.Context(), dev.ID, p)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if s.events != nil {
		s.events.Publish("device.updated", map[string]any{"device_id": updated.ID})
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":          true,
		"device_id":   updated.ID,
		"device_name": updated.Name,
	})
}

func parseAnyInt64(v any) int64 {
	switch val := v.(type) {
	case json.Number:
		if i, err := val.Int64(); err == nil {
			return i
		}
		if f, err := val.Float64(); err == nil {
			return int64(f)
		}
	case float64:
		return int64(val)
	case int64:
		return val
	case int:
		return int64(val)
	case string:
		if i, err := strconv.ParseInt(strings.TrimSpace(val), 10, 64); err == nil {
			return i
		}
	}
	return 0
}

func parseDeviceSMSRequest(r *http.Request) (model.SMSReceivedPayload, error) {
	r.Body = http.MaxBytesReader(nil, r.Body, 1<<20)
	ct := strings.ToLower(strings.TrimSpace(r.Header.Get("Content-Type")))

	var getVal func(string) any
	if strings.HasPrefix(ct, "application/x-www-form-urlencoded") {
		if err := r.ParseForm(); err != nil {
			return model.SMSReceivedPayload{}, err
		}
		getVal = func(k string) any { return r.FormValue(k) }
	} else if strings.HasPrefix(ct, "multipart/form-data") {
		if err := r.ParseMultipartForm(1 << 20); err != nil {
			return model.SMSReceivedPayload{}, err
		}
		getVal = func(k string) any { return r.FormValue(k) }
	} else {
		var raw map[string]any
		dec := json.NewDecoder(r.Body)
		dec.UseNumber()
		if err := dec.Decode(&raw); err != nil {
			return model.SMSReceivedPayload{}, err
		}
		getVal = func(k string) any { return raw[k] }
	}

	firstStr := func(keys ...string) string {
		for _, k := range keys {
			switch v := getVal(k).(type) {
			case string:
				if strings.TrimSpace(v) != "" {
					return strings.TrimSpace(v)
				}
			case json.Number:
				if strings.TrimSpace(v.String()) != "" {
					return strings.TrimSpace(v.String())
				}
			case []any:
				for _, item := range v {
					switch elem := item.(type) {
					case string:
						if strings.TrimSpace(elem) != "" {
							return strings.TrimSpace(elem)
						}
					case json.Number:
						if strings.TrimSpace(elem.String()) != "" {
							return strings.TrimSpace(elem.String())
						}
					}
				}
			}
		}
		return ""
	}

	return model.SMSReceivedPayload{
		ClientMsgID: firstStr("client_msg_id"),
		Slot:        int(parseAnyInt64(getVal("slot"))),
		SubID:       int(parseAnyInt64(getVal("sub_id"))),
		Carrier:     firstStr("carrier"),
		Address:     firstStr("address", "from", "sender"),
		Body:        firstStr("body", "content", "text", "message"),
		ReceivedAt:  parseAnyInt64(getVal("received_at")),
		Recipient:   firstStr("recipient", "to", "receiver", "phone"),
	}, nil
}

func (s *Server) handleDevicePushSMS(w http.ResponseWriter, r *http.Request) {
	dev := r.Context().Value(ctxDeviceKey).(*model.Device)
	p, err := parseDeviceSMSRequest(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid request payload")
		return
	}
	if strings.TrimSpace(p.Address) == "" && strings.TrimSpace(p.Body) == "" {
		writeError(w, http.StatusBadRequest, "address or body is required")
		return
	}
	ua := strings.ToLower(r.UserAgent())
	if dev.Model == "" && strings.Contains(ua, "shortcut") {
		if updated, err := s.store.UpdateDeviceMetadata(r.Context(), dev.ID, model.DeviceInfoPayload{
			Model: "iPhone (快捷指令)",
		}); err == nil && s.events != nil {
			s.events.Publish("device.updated", map[string]any{"device_id": updated.ID})
		}
	} else {
		_ = s.store.TouchDeviceLastSeen(r.Context(), dev.ID)
	}
	msg, inserted, err := s.ingest.IngestInboundSMS(r.Context(), dev.ID, p)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":         true,
		"duplicate":  !inserted,
		"message_id": msg.ID,
	})
}

func (s *Server) handleDevicePushSync(w http.ResponseWriter, r *http.Request) {
	dev := r.Context().Value(ctxDeviceKey).(*model.Device)
	var p model.SyncSMSResultPayload
	if err := decodeJSON(r, &p); err != nil {
		writeError(w, http.StatusBadRequest, "invalid json payload")
		return
	}
	_ = s.store.TouchDeviceLastSeen(r.Context(), dev.ID)
	inserted, err := s.ingest.IngestSyncedMessages(r.Context(), dev.ID, p.Messages)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":       true,
		"inserted": inserted,
	})
}

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	ip := auth.ClientIP(r)
	if !s.limiter.Allow(ip) {
		writeError(w, http.StatusTooManyRequests, "too many failed login attempts, try again later")
		return
	}

	var req struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid json payload")
		return
	}
	req.Username = strings.TrimSpace(req.Username)
	if req.Username == "" || req.Password == "" {
		writeError(w, http.StatusBadRequest, "username and password are required")
		return
	}

	user, err := s.store.GetAdminByUsername(r.Context(), req.Username)
	if err != nil || !auth.VerifyPassword(user.PasswordHash, req.Password) {
		s.limiter.RecordFailure(ip)
		writeError(w, http.StatusUnauthorized, "invalid username or password")
		return
	}

	rawToken, err := auth.GenerateToken("sess_", 32)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to create session")
		return
	}
	expiresAt := time.Now().Add(7 * 24 * time.Hour)
	if err := s.store.CreateSession(r.Context(), user.ID, auth.HashToken(rawToken), expiresAt.UnixMilli()); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to store session")
		return
	}
	s.limiter.Reset(ip)

	http.SetCookie(w, &http.Cookie{
		Name:     auth.SessionCookieName,
		Value:    rawToken,
		Path:     "/",
		HttpOnly: true,
		Secure:   s.isCookieSecure(r),
		SameSite: http.SameSiteStrictMode,
		MaxAge:   7 * 24 * 3600,
		Expires:  expiresAt,
	})
	writeJSON(w, http.StatusOK, map[string]any{"user": user})
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	if cookie, err := r.Cookie(auth.SessionCookieName); err == nil && strings.TrimSpace(cookie.Value) != "" {
		_ = s.store.DeleteSession(r.Context(), auth.HashToken(strings.TrimSpace(cookie.Value)))
	}
	http.SetCookie(w, &http.Cookie{
		Name:     auth.SessionCookieName,
		Value:    "",
		Path:     "/",
		HttpOnly: true,
		Secure:   s.isCookieSecure(r),
		SameSite: http.SameSiteStrictMode,
		MaxAge:   -1,
		Expires:  time.Unix(0, 0),
	})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleMe(w http.ResponseWriter, r *http.Request) {
	user := r.Context().Value(ctxUserKey).(*model.AdminUser)
	writeJSON(w, http.StatusOK, map[string]any{"user": user})
}

func (s *Server) handleChangePassword(w http.ResponseWriter, r *http.Request) {
	user := r.Context().Value(ctxUserKey).(*model.AdminUser)
	sessHash, _ := r.Context().Value(ctxSessionKey).(string)

	var req struct {
		CurrentPassword string `json:"current_password"`
		NewPassword     string `json:"new_password"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid json payload")
		return
	}
	if !auth.VerifyPassword(user.PasswordHash, req.CurrentPassword) {
		writeError(w, http.StatusUnauthorized, "current password is incorrect")
		return
	}
	if len(req.NewPassword) < 8 {
		writeError(w, http.StatusBadRequest, "new password must be at least 8 characters")
		return
	}
	hash, err := auth.HashPassword(req.NewPassword)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to hash password")
		return
	}
	if err := s.store.UpdateAdminPassword(r.Context(), user.ID, hash, sessHash); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to update password")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleEvents(w http.ResponseWriter, r *http.Request) {
	if s.events == nil {
		writeError(w, http.StatusServiceUnavailable, "event stream unavailable")
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeError(w, http.StatusInternalServerError, "streaming unsupported")
		return
	}

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")

	ch, unsubscribe := s.events.Subscribe()
	defer unsubscribe()

	_, _ = fmt.Fprint(w, ": connected\n\n")
	flusher.Flush()

	ticker := time.NewTicker(25 * time.Second)
	defer ticker.Stop()

	for {
		select {
		case <-r.Context().Done():
			return
		case msg, ok := <-ch:
			if !ok {
				return
			}
			_, _ = fmt.Fprintf(w, "data: %s\n\n", msg)
			flusher.Flush()
		case <-ticker.C:
			_, _ = fmt.Fprint(w, ": ping\n\n")
			flusher.Flush()
		}
	}
}

// --- Devices ---

func (s *Server) handleListDevices(w http.ResponseWriter, r *http.Request) {
	devices, err := s.store.ListDevices(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": devices})
}

func (s *Server) handleV1ListDevices(w http.ResponseWriter, r *http.Request) {
	devices, err := s.store.ListDevices(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"devices": devices})
}

func (s *Server) handleCreateDevice(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name string `json:"name"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid json payload")
		return
	}
	name := strings.TrimSpace(req.Name)
	if name == "" {
		writeError(w, http.StatusBadRequest, "device name is required")
		return
	}
	rawToken, err := auth.GenerateToken("dev_", 24)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to generate token")
		return
	}
	dev, err := s.store.CreateDevice(r.Context(), name, auth.HashToken(rawToken))
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if s.events != nil {
		s.events.Publish("device.updated", map[string]any{"device_id": dev.ID})
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"device": dev,
		"token":  rawToken,
	})
}

func (s *Server) handleUpdateDevice(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var req struct {
		Name       *string        `json:"name"`
		Enabled    *bool          `json:"enabled"`
		SimAliases map[int]string `json:"sim_aliases"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid json payload")
		return
	}
	dev, err := s.store.UpdateDeviceConfig(r.Context(), id, req.Name, req.Enabled, req.SimAliases)
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "device not found")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if s.events != nil {
		s.events.Publish("device.updated", map[string]any{"device_id": dev.ID})
	}
	writeJSON(w, http.StatusOK, map[string]any{"device": dev})
}

func (s *Server) handleResetDeviceToken(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	rawToken, err := auth.GenerateToken("dev_", 24)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to generate token")
		return
	}
	if err := s.store.ResetDeviceToken(r.Context(), id, auth.HashToken(rawToken)); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "device not found")
			return
		}
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	dev, err := s.store.GetDevice(r.Context(), id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"device": dev,
		"token":  rawToken,
	})
}

func (s *Server) handleDeleteDevice(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if err := s.store.DeleteDevice(r.Context(), id); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "device not found")
			return
		}
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if s.events != nil {
		s.events.Publish("device.deleted", map[string]any{"device_id": id})
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// --- Messages ---

func (s *Server) handleListMessages(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	slot, _ := strconv.Atoi(strings.TrimSpace(q.Get("slot")))
	limit, _ := strconv.Atoi(strings.TrimSpace(q.Get("limit")))
	offset, _ := strconv.Atoi(strings.TrimSpace(q.Get("offset")))
	if limit <= 0 {
		limit = 50
	}
	if limit > 500 {
		limit = 500
	}
	if offset < 0 {
		offset = 0
	}

	items, total, err := s.store.ListMessages(r.Context(), model.MessageFilter{
		DeviceID:  q.Get("device_id"),
		Slot:      slot,
		Direction: q.Get("direction"),
		Address:   q.Get("address"),
		Query:     q.Get("q"),
		Limit:     limit,
		Offset:    offset,
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"items":  items,
		"total":  total,
		"limit":  limit,
		"offset": offset,
	})
}

func (s *Server) handleDeleteMessage(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	deleted, err := s.store.DeleteMessagesByIDs(r.Context(), []string{id})
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if deleted == 0 {
		writeError(w, http.StatusNotFound, "message not found")
		return
	}
	if s.events != nil {
		s.events.Publish("messages.synced", map[string]any{"deleted": deleted})
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "deleted": deleted})
}

func (s *Server) handleBatchDeleteMessages(w http.ResponseWriter, r *http.Request) {
	var req struct {
		IDs []string `json:"ids"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid json payload")
		return
	}
	if len(req.IDs) == 0 || len(req.IDs) > 1000 {
		writeError(w, http.StatusBadRequest, "ids must contain between 1 and 1000 items")
		return
	}
	deleted, err := s.store.DeleteMessagesByIDs(r.Context(), req.IDs)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if deleted > 0 && s.events != nil {
		s.events.Publish("messages.synced", map[string]any{"deleted": deleted})
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "deleted": deleted})
}

// --- Channels & Logs ---

type channelPayload struct {
	Name        string               `json:"name"`
	Type        string               `json:"type"`
	Enabled     *bool                `json:"enabled"`
	DeviceScope model.DeviceScope    `json:"device_scope"`
	Filter      *model.ChannelFilter `json:"filter"`
	Config      json.RawMessage      `json:"config"`
}

func validateAndMergeChannelConfig(chType string, existingRaw, incomingRaw json.RawMessage) (json.RawMessage, error) {
	switch chType {
	case model.ChannelTypeWeCom:
		var incoming, existing model.WeComConfig
		if len(existingRaw) > 0 {
			_ = json.Unmarshal(existingRaw, &existing)
		}
		if err := json.Unmarshal(incomingRaw, &incoming); err != nil {
			return nil, fmt.Errorf("invalid wecom_app config: %w", err)
		}
		incoming.CorpID = strings.TrimSpace(incoming.CorpID)
		incoming.CorpSecret = strings.TrimSpace(incoming.CorpSecret)
		incoming.ToUser = strings.TrimSpace(incoming.ToUser)
		incoming.MsgType = strings.ToLower(strings.TrimSpace(incoming.MsgType))
		if incoming.CorpSecret == "" || incoming.CorpSecret == model.SecretMask {
			incoming.CorpSecret = existing.CorpSecret
		}
		if incoming.ToUser == "" {
			incoming.ToUser = "@all"
		}
		if incoming.MsgType != "markdown" {
			incoming.MsgType = "text"
		}
		if incoming.CorpID == "" || incoming.CorpSecret == "" || incoming.AgentID <= 0 {
			return nil, errors.New("wecom_app requires corp_id, corp_secret, and positive agent_id")
		}
		return json.Marshal(incoming)

	case model.ChannelTypeFeishu:
		var incoming, existing model.FeishuConfig
		if len(existingRaw) > 0 {
			_ = json.Unmarshal(existingRaw, &existing)
		}
		if err := json.Unmarshal(incomingRaw, &incoming); err != nil {
			return nil, fmt.Errorf("invalid feishu_app config: %w", err)
		}
		incoming.AppID = strings.TrimSpace(incoming.AppID)
		incoming.AppSecret = strings.TrimSpace(incoming.AppSecret)
		incoming.ReceiveIDType = strings.TrimSpace(incoming.ReceiveIDType)
		incoming.ReceiveID = strings.TrimSpace(incoming.ReceiveID)
		incoming.MsgType = strings.ToLower(strings.TrimSpace(incoming.MsgType))
		if incoming.AppSecret == "" || incoming.AppSecret == model.SecretMask {
			incoming.AppSecret = existing.AppSecret
		}
		if incoming.ReceiveIDType == "" {
			incoming.ReceiveIDType = "open_id"
		}
		if incoming.ReceiveIDType != "open_id" && incoming.ReceiveIDType != "user_id" && incoming.ReceiveIDType != "chat_id" {
			return nil, errors.New("feishu_app receive_id_type must be open_id, user_id, or chat_id")
		}
		if incoming.MsgType != "post" {
			incoming.MsgType = "interactive"
		}
		if incoming.AppID == "" || incoming.AppSecret == "" || incoming.ReceiveID == "" {
			return nil, errors.New("feishu_app requires app_id, app_secret, and receive_id")
		}
		return json.Marshal(incoming)

	case model.ChannelTypeWebhook:
		var incoming, existing model.WebhookConfig
		if len(existingRaw) > 0 {
			_ = json.Unmarshal(existingRaw, &existing)
		}
		if err := json.Unmarshal(incomingRaw, &incoming); err != nil {
			return nil, fmt.Errorf("invalid webhook config: %w", err)
		}
		incoming.URL = strings.TrimSpace(incoming.URL)
		incoming.Secret = strings.TrimSpace(incoming.Secret)
		if incoming.Secret == "" || incoming.Secret == model.SecretMask {
			incoming.Secret = existing.Secret
		}
		parsed, err := url.Parse(incoming.URL)
		if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
			return nil, errors.New("webhook url must be a valid http(s) URL")
		}
		return json.Marshal(incoming)

	default:
		return nil, errors.New("unsupported channel type; must be wecom_app, feishu_app, or webhook")
	}
}

func (s *Server) listRedactedChannels(ctx context.Context) ([]model.Channel, error) {
	channels, err := s.store.ListChannels(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]model.Channel, 0, len(channels))
	for _, ch := range channels {
		out = append(out, ch.Redacted())
	}
	return out, nil
}

func (s *Server) handleListChannels(w http.ResponseWriter, r *http.Request) {
	items, err := s.listRedactedChannels(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (s *Server) handleV1ListChannels(w http.ResponseWriter, r *http.Request) {
	items, err := s.listRedactedChannels(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"channels": items})
}

func (s *Server) handleCreateChannel(w http.ResponseWriter, r *http.Request) {
	var req channelPayload
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid json payload")
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	req.Type = strings.TrimSpace(req.Type)
	if req.Name == "" {
		writeError(w, http.StatusBadRequest, "channel name is required")
		return
	}
	if !req.DeviceScope.All && len(req.DeviceScope.DeviceIDs) == 0 {
		// If device_scope was omitted in JSON, default to "all".
		req.DeviceScope = model.DeviceScope{All: true}
	}
	mergedCfg, err := validateAndMergeChannelConfig(req.Type, nil, req.Config)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	enabled := true
	if req.Enabled != nil {
		enabled = *req.Enabled
	}
	filter := model.CleanChannelFilter(model.ChannelFilter{})
	if req.Filter != nil {
		filter = model.CleanChannelFilter(*req.Filter)
	}
	ch, err := s.store.CreateChannel(r.Context(), &model.Channel{
		Name:        req.Name,
		Type:        req.Type,
		Enabled:     enabled,
		DeviceScope: req.DeviceScope,
		Filter:      filter,
		Config:      mergedCfg,
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"channel": ch.Redacted()})
}

func (s *Server) handleUpdateChannel(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	existing, err := s.store.GetChannel(r.Context(), id)
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "channel not found")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	var req channelPayload
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid json payload")
		return
	}
	if strings.TrimSpace(req.Name) != "" {
		existing.Name = strings.TrimSpace(req.Name)
	}
	if strings.TrimSpace(req.Type) != "" && strings.TrimSpace(req.Type) != existing.Type {
		writeError(w, http.StatusBadRequest, "channel type cannot be changed after creation")
		return
	}
	if req.Enabled != nil {
		existing.Enabled = *req.Enabled
	}
	if req.DeviceScope.All || req.DeviceScope.DeviceIDs != nil {
		existing.DeviceScope = req.DeviceScope
	}
	if req.Filter != nil {
		existing.Filter = model.CleanChannelFilter(*req.Filter)
	}
	if len(req.Config) > 0 && string(req.Config) != "null" {
		mergedCfg, err := validateAndMergeChannelConfig(existing.Type, existing.Config, req.Config)
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		existing.Config = mergedCfg
	}

	updated, err := s.store.UpdateChannel(r.Context(), existing)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"channel": updated.Redacted()})
}

func (s *Server) handleDeleteChannel(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if err := s.store.DeleteChannel(r.Context(), id); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "channel not found")
			return
		}
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleTestChannel(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	ch, err := s.store.GetChannel(r.Context(), id)
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "channel not found")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if s.dispatcher == nil {
		writeError(w, http.StatusNotImplemented, "forward dispatcher not initialized")
		return
	}
	logEntry, testErr := s.dispatcher.TestChannel(r.Context(), *ch)
	if testErr != nil {
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":    false,
			"error": testErr.Error(),
			"log":   logEntry,
		})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":  true,
		"log": logEntry,
	})
}

func (s *Server) handleListForwardLogs(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	limit, _ := strconv.Atoi(strings.TrimSpace(q.Get("limit")))
	logs, err := s.store.ListForwardLogs(r.Context(), q.Get("channel_id"), limit)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": logs})
}

// --- API Keys ---

func (s *Server) handleListAPIKeys(w http.ResponseWriter, r *http.Request) {
	keys, err := s.store.ListAPIKeys(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": keys})
}

func (s *Server) handleCreateAPIKey(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name string `json:"name"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid json payload")
		return
	}
	name := strings.TrimSpace(req.Name)
	if name == "" {
		writeError(w, http.StatusBadRequest, "api key name is required")
		return
	}
	rawKey, err := auth.GenerateToken("sk_", 24)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to generate api key")
		return
	}
	prefix := rawKey
	if len(prefix) > 12 {
		prefix = prefix[:12]
	}
	key, err := s.store.CreateAPIKey(r.Context(), name, prefix, auth.HashToken(rawKey))
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"api_key": key,
		"key":     rawKey,
	})
}

func (s *Server) handleUpdateAPIKey(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var req struct {
		Name    *string `json:"name"`
		Enabled *bool   `json:"enabled"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid json payload")
		return
	}
	key, err := s.store.UpdateAPIKey(r.Context(), id, req.Name, req.Enabled)
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "api key not found")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"api_key": key})
}

func (s *Server) handleDeleteAPIKey(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if err := s.store.DeleteAPIKey(r.Context(), id); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "api key not found")
			return
		}
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// --- Settings ---

func (s *Server) handleGetSettings(w http.ResponseWriter, r *http.Request) {
	maxCount, err := s.store.GetMaxRetainedMessages(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"max_retained_messages": maxCount,
	})
}

func (s *Server) handleUpdateSettings(w http.ResponseWriter, r *http.Request) {
	var req struct {
		MaxRetainedMessages *int `json:"max_retained_messages"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid json payload")
		return
	}
	if req.MaxRetainedMessages == nil || *req.MaxRetainedMessages < 0 || *req.MaxRetainedMessages > 100000 {
		writeError(w, http.StatusBadRequest, "max_retained_messages must be between 0 and 100000")
		return
	}
	pruned, err := s.store.SetMaxRetainedMessages(r.Context(), *req.MaxRetainedMessages)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if pruned > 0 && s.events != nil {
		s.events.Publish("messages.synced", map[string]any{"pruned": pruned})
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"max_retained_messages": *req.MaxRetainedMessages,
		"pruned":                pruned,
	})
}

// --- Static SPA Fallback ---

func (s *Server) handleSPA(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	cleanPath := strings.TrimPrefix(path.Clean("/"+r.URL.Path), "/")
	if cleanPath == "" {
		cleanPath = "index.html"
	}

	if info, err := fs.Stat(s.webFS, cleanPath); err == nil && !info.IsDir() {
		if strings.HasPrefix(cleanPath, "assets/") {
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		}
		http.FileServer(http.FS(s.webFS)).ServeHTTP(w, r)
		return
	}

	// SPA client-side route fallback -> index.html
	indexBytes, err := fs.ReadFile(s.webFS, "index.html")
	if err != nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	_, _ = w.Write(indexBytes)
}

// --- JSON Helpers ---

func decodeJSON(r *http.Request, dst any) error {
	r.Body = http.MaxBytesReader(nil, r.Body, 1<<20)
	dec := json.NewDecoder(r.Body)
	return dec.Decode(dst)
}

func writeJSON(w http.ResponseWriter, status int, data any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(data)
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]any{"error": msg})
}
