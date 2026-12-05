package relay

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/coder/websocket"
	"github.com/mc373906408/codex-mobile-bridge-server/internal/store"
)

var ErrNoticeUnavailable = errors.New("notification gateway unavailable")
var ErrNoticeCapacity = errors.New("notification capacity")

type NoticeResult struct {
	Status     int    `json:"status"`
	Ciphertext string `json:"ciphertext"`
}

type noticeRequest struct {
	gateway *peer
	binding string
	result  chan NoticeResult
}

type NoticeWatch struct {
	device  store.Device
	binding store.Binding
	changed chan struct{}
	cancel  context.CancelFunc
}

func (h *Hub) RequestNotice(ctx context.Context, d store.Device, b store.Binding, id, operation, ciphertext string) (NoticeResult, error) {
	h.mu.Lock()
	gateway := h.gateways[b.GatewayID]
	if gateway == nil || !gateway.notifications || gateway.conn == nil || gateway.ctx.Err() != nil || gateway.device.AccountID != d.AccountID {
		h.mu.Unlock()
		return NoticeResult{}, ErrNoticeUnavailable
	}
	count := 0
	for _, pending := range h.notices {
		if pending.gateway == gateway {
			count++
		}
	}
	if h.notices[id] != nil || count >= min(8, h.config.MaxPerGateway) || len(h.notices) >= h.config.MaxConnections {
		h.mu.Unlock()
		return NoticeResult{}, ErrNoticeCapacity
	}
	pending := &noticeRequest{gateway: gateway, binding: b.ID, result: make(chan NoticeResult, 1)}
	h.notices[id] = pending
	h.mu.Unlock()
	defer func() { h.mu.Lock(); delete(h.notices, id); h.mu.Unlock() }()
	data, _ := json.Marshal(map[string]any{"kind": "notification_request", "origin": h.config.Origin,
		"account_id": d.AccountID, "device_id": b.GatewayID, "binding_id": b.ID, "access_revision": b.AccessRevision,
		"request_id": id, "operation": operation, "ciphertext": ciphertext})
	write, finish := context.WithTimeout(ctx, 2*time.Second)
	err := gateway.conn.Write(write, websocket.MessageText, data)
	finish()
	if err != nil {
		return NoticeResult{}, ErrNoticeUnavailable
	}
	select {
	case result := <-pending.result:
		return result, nil
	case <-ctx.Done():
		return NoticeResult{}, ErrNoticeUnavailable
	case <-gateway.ctx.Done():
		return NoticeResult{}, ErrNoticeUnavailable
	}
}

func (h *Hub) ReplyNotice(d store.Device, binding, request string, result NoticeResult) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	p := h.notices[request]
	if p == nil || p.binding != binding || p.gateway != h.gateways[d.ID] || p.gateway.ctx.Err() != nil ||
		p.gateway.device.AccountID != d.AccountID || p.gateway.device.SessionID != d.SessionID {
		return false
	}
	select {
	case p.result <- result:
		return true
	default:
		return false
	}
}

func (h *Hub) WatchNotice(ctx context.Context, d store.Device, b store.Binding) (context.Context, <-chan struct{}, func(), bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	count := 0
	for w := range h.noticeWatches {
		if w.binding.ID == b.ID {
			count++
		}
	}
	if h.connectionsLocked() >= h.config.MaxConnections || count >= 4 {
		return ctx, nil, func() {}, false
	}
	ctx, cancel := context.WithCancel(ctx)
	w := &NoticeWatch{device: d, binding: b, changed: make(chan struct{}, 1), cancel: cancel}
	h.noticeWatches[w] = struct{}{}
	w.changed <- struct{}{}
	return ctx, w.changed, func() {
		cancel()
		h.mu.Lock()
		delete(h.noticeWatches, w)
		h.mu.Unlock()
	}, true
}

func (h *Hub) NoticeChanged(d store.Device, ids map[string]bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for w := range h.noticeWatches {
		if w.device.AccountID == d.AccountID && w.binding.GatewayID == d.ID && ids[w.binding.ID] {
			select {
			case w.changed <- struct{}{}:
			default:
			}
		}
	}
}

func (h *Hub) closeNotices(matches func(*NoticeWatch) bool) {
	for w := range h.noticeWatches {
		if matches(w) {
			w.cancel()
		}
	}
}
