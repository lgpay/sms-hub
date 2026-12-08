package ingest

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/lgpay/sms-hub/server/internal/auth"
	"github.com/lgpay/sms-hub/server/internal/model"
	"github.com/lgpay/sms-hub/server/internal/store"
)

// Forwarder dispatches newly received inbound messages to configured channels.
type Forwarder interface {
	DispatchMessage(ctx context.Context, dev model.Device, msg model.Message)
}

// EventPublisher broadcasts state updates to admin SSE listeners.
type EventPublisher interface {
	Publish(eventType string, data any)
}

// Service handles idempotent inbound SMS ingestion, historical sync batching, and channel forwarding.
type Service struct {
	store     *store.Store
	forwarder Forwarder
	events    EventPublisher
}

// New creates a new ingest Service.
func New(st *store.Store, fwd Forwarder, ev EventPublisher) *Service {
	return &Service{
		store:     st,
		forwarder: fwd,
		events:    ev,
	}
}

func (s *Service) publish(eventType string, data any) {
	if s.events != nil {
		s.events.Publish(eventType, data)
	}
}

// normalizePhone keeps digits only so that +86 138... and 138... style numbers compare consistently.
func normalizePhone(raw string) string {
	var b strings.Builder
	for _, r := range raw {
		if r >= '0' && r <= '9' {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func samePhone(a, b string) bool {
	na, nb := normalizePhone(a), normalizePhone(b)
	if na == "" || nb == "" {
		return false
	}
	if na == nb {
		return true
	}
	const tail = 8
	if len(na) >= tail && len(nb) >= tail {
		return na[len(na)-tail:] == nb[len(nb)-tail:]
	}
	return false
}

// resolveRecipientSlot maps a receiving phone number (or SIM alias) to a device SIM slot.
// Unknown numbers reuse an existing slot without a bound number first, then allocate the next free slot.
func (s *Service) resolveRecipientSlot(ctx context.Context, dev *model.Device, recipient string) (int, string, error) {
	recipient = strings.TrimSpace(recipient)
	maxSlot := 0
	emptyIdx := -1
	for i, sim := range dev.Sims {
		if sim.Slot > maxSlot {
			maxSlot = sim.Slot
		}
		if sim.Slot <= 0 {
			continue
		}
		if samePhone(sim.Number, recipient) || (strings.TrimSpace(sim.Alias) != "" && strings.EqualFold(strings.TrimSpace(sim.Alias), recipient)) {
			label := strings.TrimSpace(sim.Carrier)
			if label == "" {
				label = strings.TrimSpace(sim.Number)
			}
			return sim.Slot, label, nil
		}
		if strings.TrimSpace(sim.Number) == "" && (emptyIdx == -1 || sim.Slot < dev.Sims[emptyIdx].Slot) {
			emptyIdx = i
		}
	}

	sims := append([]model.SimInfo{}, dev.Sims...)
	var assignedSlot int
	var label string
	if emptyIdx >= 0 {
		sims[emptyIdx].Number = recipient
		assignedSlot = sims[emptyIdx].Slot
		label = strings.TrimSpace(sims[emptyIdx].Carrier)
		if label == "" {
			label = recipient
		}
	} else {
		if maxSlot >= 8 {
			return 0, recipient, errors.New("too many recipient numbers")
		}
		assignedSlot = maxSlot + 1
		label = recipient
		sims = append(sims, model.SimInfo{Slot: assignedSlot, Number: recipient})
	}
	if _, err := s.store.UpdateDeviceMetadata(ctx, dev.ID, model.DeviceInfoPayload{Sims: sims}); err != nil {
		return 0, recipient, err
	}
	if s.events != nil {
		s.events.Publish("device.updated", map[string]any{"device_id": dev.ID})
	}
	return assignedSlot, label, nil
}

// IngestInboundSMS stores an inbound SMS idempotently, emits SSE events, and dispatches forwarders.
func (s *Service) IngestInboundSMS(ctx context.Context, deviceID string, p model.SMSReceivedPayload) (model.Message, bool, error) {
	clientMsgID := strings.TrimSpace(p.ClientMsgID)
	dev, err := s.store.GetDevice(ctx, deviceID)
	if err != nil {
		return model.Message{}, false, err
	}
	carrier := strings.TrimSpace(p.Carrier)
	if p.Slot <= 0 && strings.TrimSpace(p.Recipient) != "" {
		slot, label, derr := s.resolveRecipientSlot(ctx, dev, p.Recipient)
		if derr == nil {
			p.Slot = slot
			if carrier == "" {
				carrier = label
			}
			if refreshed, gerr := s.store.GetDevice(ctx, deviceID); gerr == nil {
				dev = refreshed
			}
		}
	}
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
	inserted, err := s.store.InsertMessageIdempotent(ctx, &msg)
	if err != nil {
		return model.Message{}, false, err
	}

	if inserted {
		if stored, err := s.store.GetMessage(ctx, msg.ID); err == nil {
			msg = *stored
		}
		_, _ = s.store.EnforceMessageRetention(ctx)
		s.publish("message.created", msg)
		if s.forwarder != nil {
			s.forwarder.DispatchMessage(ctx, *dev, msg)
		}
	}
	return msg, inserted, nil
}

// IngestSyncedMessages inserts historical SMS records idempotently without triggering live channel forwarding.
func (s *Service) IngestSyncedMessages(ctx context.Context, deviceID string, items []model.SyncSMSItem) (int, error) {
	dev, err := s.store.GetDevice(ctx, deviceID)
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
	inserted, err := s.store.InsertMessageBatchIdempotent(ctx, batch)
	if err != nil {
		return 0, err
	}
	if inserted > 0 {
		_, _ = s.store.EnforceMessageRetention(ctx)
		s.publish("messages.synced", map[string]any{"device_id": deviceID, "inserted": inserted})
	}
	return inserted, nil
}
