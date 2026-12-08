package hub

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"
	"github.com/lgpay/sms-hub/server/internal/auth"
	"github.com/lgpay/sms-hub/server/internal/model"
	"github.com/lgpay/sms-hub/server/internal/store"
)

var (
	ErrDeviceOffline = errors.New("device is offline")
)

const (
	defaultPingPeriod = 25 * time.Second
	defaultPongWait   = 70 * time.Second
	defaultWriteWait  = 10 * time.Second
	maxWSMessageBytes = 2 * 1024 * 1024 // 2 MB to safely accommodate sync_sms_result batches
)

// Forwarder dispatches newly received inbound messages to configured channels.
type Forwarder interface {
	DispatchMessage(ctx context.Context, dev model.Device, msg model.Message)
}

// EventPublisher broadcasts state updates to admin SSE listeners.
type EventPublisher interface {
	Publish(eventType string, data any)
}

// Hub manages active Android WebSocket device sessions and command routing.
type Hub struct {
	store      *store.Store
	forwarder  Forwarder
	events     EventPublisher
	pingPeriod time.Duration
	pongWait   time.Duration
	writeWait  time.Duration

	mu      sync.RWMutex
	clients map[string]*clientConn
	waiters map[string]chan model.Message

	upgrader websocket.Upgrader
}

type clientConn struct {
	hub      *Hub
	deviceID string
	conn     *websocket.Conn
	sendCh   chan []byte
	closeMu  sync.Mutex
	closed   bool
}

// New creates a Hub instance backed by store.
func New(st *store.Store, fwd Forwarder, ev EventPublisher) *Hub {
	return &Hub{
		store:      st,
		forwarder:  fwd,
		events:     ev,
		pingPeriod: defaultPingPeriod,
		pongWait:   defaultPongWait,
		writeWait:  defaultWriteWait,
		clients:    make(map[string]*clientConn),
		waiters:    make(map[string]chan model.Message),
		upgrader: websocket.Upgrader{
			ReadBufferSize:  4096,
			WriteBufferSize: 4096,
			CheckOrigin: func(r *http.Request) bool {
				return true
			},
		},
	}
}

// SetForwarder sets or replaces the channel forwarder (useful during initialization wiring).
func (h *Hub) SetForwarder(fwd Forwarder) {
	h.forwarder = fwd
}

// IsOnline reports whether a device currently has an active WebSocket connection in the hub.
func (h *Hub) IsOnline(deviceID string) bool {
	h.mu.RLock()
	defer h.mu.RUnlock()
	_, ok := h.clients[deviceID]
	return ok
}

// DisconnectDevice forcefully closes an active WebSocket session for deviceID if present.
func (h *Hub) DisconnectDevice(deviceID string) {
	h.mu.RLock()
	c := h.clients[deviceID]
	h.mu.RUnlock()
	if c != nil {
		c.close()
	}
}

// ServeWS handles GET /ws/device authenticated strictly via "Authorization: Bearer <device_token>".
func (h *Hub) ServeWS(w http.ResponseWriter, r *http.Request) {
	rawToken := auth.ExtractBearer(r)
	if rawToken == "" {
		http.Error(w, "missing bearer token", http.StatusUnauthorized)
		return
	}
	dev, err := h.store.GetDeviceByTokenHash(r.Context(), auth.HashToken(rawToken))
	if err != nil || !dev.Enabled {
		http.Error(w, "unauthorized device", http.StatusUnauthorized)
		return
	}

	conn, err := h.upgrader.Upgrade(w, r, nil)
	if err != nil {
		log.Printf("ws upgrade failed for device %s: %v", dev.ID, err)
		return
	}

	client := &clientConn{
		hub:      h,
		deviceID: dev.ID,
		conn:     conn,
		sendCh:   make(chan []byte, 64),
	}
	h.register(client)

	go client.writePump()
	client.readPump()
}

func (h *Hub) register(c *clientConn) {
	h.mu.Lock()
	prev := h.clients[c.deviceID]
	h.clients[c.deviceID] = c
	h.mu.Unlock()

	if prev != nil {
		prev.close()
	}

	if err := h.store.SetDeviceOnline(context.Background(), c.deviceID, true); err != nil {
		log.Printf("set device online error (%s): %v", c.deviceID, err)
	}
	h.publish("device.updated", map[string]any{"device_id": c.deviceID, "online": true})
}

func (h *Hub) unregister(c *clientConn) {
	c.close()

	h.mu.Lock()
	current := h.clients[c.deviceID]
	removed := current == c
	if removed {
		delete(h.clients, c.deviceID)
	}
	h.mu.Unlock()

	if removed {
		if err := h.store.SetDeviceOnline(context.Background(), c.deviceID, false); err != nil {
			log.Printf("set device offline error (%s): %v", c.deviceID, err)
		}
		h.publish("device.updated", map[string]any{"device_id": c.deviceID, "online": false})
	}
}

func (h *Hub) publish(eventType string, data any) {
	if h.events != nil {
		h.events.Publish(eventType, data)
	}
}

func (c *clientConn) enqueue(payload []byte) bool {
	c.closeMu.Lock()
	defer c.closeMu.Unlock()
	if c.closed {
		return false
	}
	select {
	case c.sendCh <- payload:
		return true
	default:
		return false
	}
}

func (c *clientConn) close() {
	c.closeMu.Lock()
	if c.closed {
		c.closeMu.Unlock()
		return
	}
	c.closed = true
	close(c.sendCh)
	c.closeMu.Unlock()
	_ = c.conn.Close()
}

func (c *clientConn) writePump() {
	ticker := time.NewTicker(c.hub.pingPeriod)
	defer func() {
		ticker.Stop()
		c.close()
	}()

	for {
		select {
		case msg, ok := <-c.sendCh:
			_ = c.conn.SetWriteDeadline(time.Now().Add(c.hub.writeWait))
			if !ok {
				_ = c.conn.WriteMessage(websocket.CloseMessage, []byte{})
				return
			}
			if err := c.conn.WriteMessage(websocket.TextMessage, msg); err != nil {
				return
			}
		case <-ticker.C:
			deadline := time.Now().Add(c.hub.writeWait)
			if err := c.conn.WriteControl(websocket.PingMessage, nil, deadline); err != nil {
				return
			}
		}
	}
}

func (c *clientConn) readPump() {
	defer c.hub.unregister(c)

	c.conn.SetReadLimit(maxWSMessageBytes)
	_ = c.conn.SetReadDeadline(time.Now().Add(c.hub.pongWait))
	c.conn.SetPongHandler(func(string) error {
		_ = c.conn.SetReadDeadline(time.Now().Add(c.hub.pongWait))
		return nil
	})

	for {
		_, data, err := c.conn.ReadMessage()
		if err != nil {
			if websocket.IsUnexpectedCloseError(err, websocket.CloseGoingAway, websocket.CloseNormalClosure) {
				log.Printf("ws read closed (%s): %v", c.deviceID, err)
			}
			return
		}
		_ = c.conn.SetReadDeadline(time.Now().Add(c.hub.pongWait))
		c.hub.handleIncoming(c, data)
	}
}

func (h *Hub) sendEnvelope(c *clientConn, envType, id string, payload any) bool {
	payloadBytes, err := json.Marshal(payload)
	if err != nil {
		return false
	}
	env := model.WSEnvelope{
		Type:    envType,
		ID:      id,
		TS:      time.Now().UnixMilli(),
		Payload: payloadBytes,
	}
	raw, err := json.Marshal(env)
	if err != nil {
		return false
	}
	return c.enqueue(raw)
}

func (h *Hub) sendAck(c *clientConn, id string, extra map[string]any) {
	if id == "" {
		return
	}
	body := map[string]any{"ok": true}
	for k, v := range extra {
		body[k] = v
	}
	h.sendEnvelope(c, "ack", id, body)
}

func (h *Hub) handleIncoming(c *clientConn, raw []byte) {
	var env model.WSEnvelope
	if err := json.Unmarshal(raw, &env); err != nil {
		log.Printf("invalid ws envelope from %s: %v", c.deviceID, err)
		return
	}

	ctx := context.Background()
	switch env.Type {
	case "hello":
		var p model.HelloPayload
		if err := json.Unmarshal(env.Payload, &p); err != nil {
			log.Printf("invalid hello payload from %s: %v", c.deviceID, err)
			return
		}
		if _, err := h.store.UpdateDeviceHello(ctx, c.deviceID, p); err != nil {
			log.Printf("update device hello error (%s): %v", c.deviceID, err)
			return
		}
		h.publish("device.updated", map[string]any{"device_id": c.deviceID, "online": true})
		h.sendAck(c, env.ID, nil)

	case "heartbeat":
		var p model.HeartbeatPayload
		if err := json.Unmarshal(env.Payload, &p); err != nil {
			log.Printf("invalid heartbeat payload from %s: %v", c.deviceID, err)
			return
		}
		if _, err := h.store.UpdateDeviceHeartbeat(ctx, c.deviceID, p); err != nil {
			log.Printf("update device heartbeat error (%s): %v", c.deviceID, err)
			return
		}
		h.publish("device.updated", map[string]any{"device_id": c.deviceID, "online": true})
		h.sendAck(c, env.ID, nil)

	case "sms_received":
		var p model.SMSReceivedPayload
		if err := json.Unmarshal(env.Payload, &p); err != nil {
			log.Printf("invalid sms_received payload from %s: %v", c.deviceID, err)
			return
		}
		msg, inserted, err := h.IngestInboundSMS(ctx, c.deviceID, env.ID, env.TS, p)
		if err != nil {
			log.Printf("ingest inbound sms error (%s): %v", c.deviceID, err)
			return
		}
		ackID := env.ID
		if ackID == "" {
			ackID = msg.ClientMsgID
		}
		h.sendAck(c, ackID, map[string]any{"duplicate": !inserted})

	case "send_sms_result":
		var p model.SendSMSResultPayload
		if err := json.Unmarshal(env.Payload, &p); err != nil {
			log.Printf("invalid send_sms_result payload from %s: %v", c.deviceID, err)
			return
		}
		status := "failed"
		if strings.EqualFold(strings.TrimSpace(p.Status), "sent") {
			status = "sent"
		}
		updated, err := h.store.UpdateOutboundResult(ctx, p.TaskID, status, p.Error, p.SentAt)
		if err != nil {
			log.Printf("update outbound result error (%s): %v", p.TaskID, err)
		} else {
			h.notifyWaiter(p.TaskID, *updated)
			h.publish("message.updated", *updated)
		}
		h.sendAck(c, env.ID, nil)

	case "sync_sms_result":
		var p model.SyncSMSResultPayload
		if err := json.Unmarshal(env.Payload, &p); err != nil {
			log.Printf("invalid sync_sms_result payload from %s: %v", c.deviceID, err)
			return
		}
		inserted, err := h.IngestSyncedMessages(ctx, c.deviceID, p.Messages)
		if err != nil {
			log.Printf("batch insert sync sms error (%s): %v", c.deviceID, err)
			return
		}
		h.sendAck(c, env.ID, map[string]any{"inserted": inserted})
	}
}

// IngestInboundSMS stores an inbound SMS idempotently, emits SSE events, and dispatches forwarders.
func (h *Hub) IngestInboundSMS(ctx context.Context, deviceID, fallbackID string, fallbackTS int64, p model.SMSReceivedPayload) (model.Message, bool, error) {
	clientMsgID := strings.TrimSpace(p.ClientMsgID)
	if clientMsgID == "" {
		clientMsgID = strings.TrimSpace(fallbackID)
	}
	dev, err := h.store.GetDevice(ctx, deviceID)
	if err != nil {
		return model.Message{}, false, err
	}
	carrier := strings.TrimSpace(p.Carrier)
	if carrier == "" && p.Slot > 0 {
		for _, sim := range dev.Sims {
			if sim.Slot == p.Slot && sim.Carrier != "" {
				carrier = sim.Carrier
				break
			}
		}
	}
	msgTime := p.ReceivedAt
	if msgTime <= 0 {
		msgTime = fallbackTS
	}
	if msgTime <= 0 {
		msgTime = time.Now().UnixMilli()
	}

	msg := model.Message{
		ID:          auth.NewUUID(),
		DeviceID:    deviceID,
		ClientMsgID: clientMsgID,
		Direction:   "in",
		Slot:        p.Slot,
		Carrier:     carrier,
		Address:     strings.TrimSpace(p.Address),
		Body:        p.Body,
		Status:      "received",
		MsgTime:     msgTime,
		CreatedAt:   time.Now().UnixMilli(),
	}
	inserted, err := h.store.InsertMessageIdempotent(ctx, &msg)
	if err != nil {
		return model.Message{}, false, err
	}

	if inserted {
		if stored, err := h.store.GetMessage(ctx, msg.ID); err == nil {
			msg = *stored
		}
		h.publish("message.created", msg)
		if h.forwarder != nil {
			h.forwarder.DispatchMessage(ctx, *dev, msg)
		}
	}
	return msg, inserted, nil
}

// IngestSyncedMessages inserts historical SMS records idempotently without triggering live channel forwarding.
func (h *Hub) IngestSyncedMessages(ctx context.Context, deviceID string, items []model.SyncSMSItem) (int, error) {
	dev, err := h.store.GetDevice(ctx, deviceID)
	if err != nil {
		return 0, err
	}
	batch := make([]model.Message, 0, len(items))
	now := time.Now().UnixMilli()
	for _, item := range items {
		dir := "in"
		status := "received"
		if strings.EqualFold(strings.TrimSpace(item.Direction), "out") {
			dir = "out"
			status = "sent"
		}
		msgTime := item.MsgTime
		if msgTime <= 0 {
			msgTime = item.ReceivedAt
		}
		if msgTime <= 0 {
			msgTime = now
		}
		carrier := strings.TrimSpace(item.Carrier)
		if carrier == "" && item.Slot > 0 {
			for _, sim := range dev.Sims {
				if sim.Slot == item.Slot && sim.Carrier != "" {
					carrier = sim.Carrier
					break
				}
			}
		}
		batch = append(batch, model.Message{
			ID:          auth.NewUUID(),
			DeviceID:    deviceID,
			ClientMsgID: strings.TrimSpace(item.ClientMsgID),
			Direction:   dir,
			Slot:        item.Slot,
			Carrier:     carrier,
			Address:     strings.TrimSpace(item.Address),
			Body:        item.Body,
			Status:      status,
			MsgTime:     msgTime,
			CreatedAt:   now,
		})
	}
	inserted, err := h.store.InsertMessageBatchIdempotent(ctx, batch)
	if err != nil {
		return 0, err
	}
	if inserted > 0 {
		h.publish("messages.synced", map[string]any{"device_id": deviceID, "inserted": inserted})
	}
	return inserted, nil
}

func (h *Hub) registerWaiter(taskID string) chan model.Message {
	ch := make(chan model.Message, 1)
	h.mu.Lock()
	h.waiters[taskID] = ch
	h.mu.Unlock()
	return ch
}

func (h *Hub) unregisterWaiter(taskID string) {
	h.mu.Lock()
	delete(h.waiters, taskID)
	h.mu.Unlock()
}

func (h *Hub) notifyWaiter(taskID string, msg model.Message) {
	h.mu.Lock()
	ch, ok := h.waiters[taskID]
	if ok {
		delete(h.waiters, taskID)
	}
	h.mu.Unlock()
	if ok {
		select {
		case ch <- msg:
		default:
		}
	}
}

// SendSMS dispatches a send_sms command to an online device and waits up to waitTimeout for send_sms_result.
func (h *Hub) SendSMS(ctx context.Context, deviceID string, slot int, to, text string, waitTimeout time.Duration) (*model.Message, error) {
	dev, err := h.store.GetDevice(ctx, deviceID)
	if err != nil {
		return nil, err
	}
	if !dev.Enabled {
		return nil, ErrDeviceOffline
	}

	h.mu.RLock()
	client := h.clients[deviceID]
	h.mu.RUnlock()
	if client == nil {
		return nil, ErrDeviceOffline
	}

	carrier := ""
	for _, sim := range dev.Sims {
		if sim.Slot == slot {
			carrier = sim.Carrier
			break
		}
	}

	taskID := auth.NewUUID()
	now := time.Now().UnixMilli()
	msg := model.Message{
		ID:        taskID,
		DeviceID:  deviceID,
		Direction: "out",
		Slot:      slot,
		Carrier:   carrier,
		Address:   to,
		Body:      text,
		Status:    "pending",
		MsgTime:   now,
		CreatedAt: now,
	}
	if err := h.store.CreateOutboundMessage(ctx, &msg); err != nil {
		return nil, err
	}

	waitCh := h.registerWaiter(taskID)
	sent := h.sendEnvelope(client, "send_sms", taskID, model.SendSMSCommand{
		TaskID: taskID,
		Slot:   slot,
		To:     to,
		Text:   text,
	})
	if !sent {
		h.unregisterWaiter(taskID)
		updated, _ := h.store.UpdateOutboundResult(ctx, taskID, "failed", "device disconnected before dispatch", 0)
		if updated != nil {
			return updated, ErrDeviceOffline
		}
		return &msg, ErrDeviceOffline
	}
	h.publish("message.created", msg)

	if waitTimeout <= 0 {
		waitTimeout = 15 * time.Second
	}
	timer := time.NewTimer(waitTimeout)
	defer timer.Stop()

	select {
	case res := <-waitCh:
		return &res, nil
	case <-timer.C:
		h.unregisterWaiter(taskID)
		current, err := h.store.GetMessage(ctx, taskID)
		if err != nil {
			return &msg, nil
		}
		return current, nil
	case <-ctx.Done():
		h.unregisterWaiter(taskID)
		current, err := h.store.GetMessage(ctx, taskID)
		if err != nil {
			return &msg, ctx.Err()
		}
		return current, nil
	}
}

// SyncSMS sends a sync_sms command to an online device.
func (h *Hub) SyncSMS(ctx context.Context, deviceID string, limit int, box string) (string, error) {
	dev, err := h.store.GetDevice(ctx, deviceID)
	if err != nil {
		return "", err
	}
	if !dev.Enabled {
		return "", ErrDeviceOffline
	}

	h.mu.RLock()
	client := h.clients[deviceID]
	h.mu.RUnlock()
	if client == nil {
		return "", ErrDeviceOffline
	}

	if limit <= 0 {
		limit = 100
	}
	if limit > 1000 {
		limit = 1000
	}
	switch strings.ToLower(strings.TrimSpace(box)) {
	case "inbox", "sent", "all":
		box = strings.ToLower(strings.TrimSpace(box))
	default:
		box = "all"
	}

	reqID := auth.NewUUID()
	if !h.sendEnvelope(client, "sync_sms", reqID, model.SyncSMSCommand{
		Limit: limit,
		Box:   box,
	}) {
		return "", ErrDeviceOffline
	}
	return reqID, nil
}
