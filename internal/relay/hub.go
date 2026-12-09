package relay

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/mc373906408/codex-mobile-bridge-server/internal/config"
	"github.com/mc373906408/codex-mobile-bridge-server/internal/security"
	"github.com/mc373906408/codex-mobile-bridge-server/internal/store"
	"github.com/mc373906408/codex-mobile-bridge-server/internal/webproxy"
)

// A control peer never queues or forwards business frames.
type peer struct {
	device        store.Device
	web           bool
	notifications bool
	binding       store.Binding
	channel       string
	conn          *websocket.Conn
	ctx           context.Context
	cancel        context.CancelFunc
	lastRead      time.Time
	gateway       *peer
	signals       chan []byte
	directory     chan struct{}
	presence      *time.Timer
}

type Hub struct {
	Web             *webproxy.Hub
	mu              sync.Mutex
	gateways        map[string]*peer
	gatewayRemovals map[string]struct{}
	mobiles         map[string]*peer
	directories     map[*directoryPeer]struct{}
	store           *store.Store
	config          config.Config
	transports      map[*transportPeer]struct{}
	notices         map[string]*noticeRequest
	noticeWatches   map[*NoticeWatch]struct{}
}

const ControlProtocol = "bridge-control-v1"

func New(s *store.Store, c config.Config) *Hub {
	return &Hub{Web: webproxy.New(s, c), gateways: make(map[string]*peer), gatewayRemovals: make(map[string]struct{}), mobiles: make(map[string]*peer), directories: make(map[*directoryPeer]struct{}), transports: make(map[*transportPeer]struct{}), notices: make(map[string]*noticeRequest), noticeWatches: make(map[*NoticeWatch]struct{}), store: s, config: c}
}

func (h *Hub) CloseAccount(id string) {
	h.Web.CloseAccount(id)
	h.mu.Lock()
	defer h.mu.Unlock()
	h.closeNotices(func(w *NoticeWatch) bool { return w.device.AccountID == id })
	h.closeTransport(func(link *transportPeer) bool { return link.scope.AccountID == id })
	for p := range h.directories {
		if p.device.AccountID == id {
			p.cancel()
		}
	}
	for _, p := range h.gateways {
		if p.device.AccountID == id {
			h.signalClose(p, "", "account_changed")
		}
	}
	for _, p := range h.mobiles {
		if p.device.AccountID == id {
			h.signalClose(p, p.binding.ID, "account_changed")
		}
	}
}
func (h *Hub) CloseSession(id string) {
	h.Web.CloseSession(id)
	h.mu.Lock()
	defer h.mu.Unlock()
	h.closeNotices(func(w *NoticeWatch) bool { return w.device.SessionID == id })
	h.closeTransport(func(link *transportPeer) bool {
		return link.device.SessionID == id || link.scope.GatewaySession == id || link.scope.WebSessionID == id
	})
	for p := range h.directories {
		if p.device.SessionID == id {
			p.cancel()
		}
	}
	for _, p := range h.gateways {
		if p.device.SessionID == id {
			h.signalClose(p, "", "session_changed")
		}
	}
	for _, p := range h.mobiles {
		if p.device.SessionID == id {
			h.signal(p.gateway, p.binding.ID, "session_changed")
			h.signalClose(p, p.binding.ID, "session_changed")
		}
	}
}
func (h *Hub) CloseDevice(id string) {
	h.Web.CloseDevice(id)
	h.mu.Lock()
	defer h.mu.Unlock()
	h.closeNotices(func(w *NoticeWatch) bool { return w.device.ID == id || w.binding.GatewayID == id })
	h.closeTransport(func(link *transportPeer) bool { return link.device.ID == id || link.scope.GatewayID == id })
	for p := range h.directories {
		if p.device.ID == id {
			p.cancel()
		}
	}
	for _, p := range h.gateways {
		if p.device.ID == id {
			h.signalClose(p, "", "device_changed")
		}
	}
	for _, p := range h.mobiles {
		if p.device.ID == id {
			h.signal(p.gateway, p.binding.ID, "device_changed")
			h.signalClose(p, p.binding.ID, "device_changed")
		}
	}
}
func (h *Hub) CloseBinding(account, id string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.closeNotices(func(w *NoticeWatch) bool { return w.device.AccountID == account && w.binding.ID == id })
	h.closeTransport(func(link *transportPeer) bool { return link.scope.AccountID == account && link.scope.BindingID == id })
	for _, p := range h.gateways {
		if p.device.AccountID == account {
			h.signal(p, id, "binding_changed")
		}
	}
	for _, p := range h.mobiles {
		if p.binding.ID == id {
			h.signalClose(p, id, "binding_changed")
		}
	}
}

// A signal requests an authoritative recheck rather than carrying a stale grant
// or revocation across a concurrent renewal. Only opted-in TLS peers receive it.
func (h *Hub) signal(p *peer, binding, reason string) {
	h.sendSignal(p, binding, reason, false)
}

func (h *Hub) signalClose(p *peer, binding, reason string) {
	h.sendSignal(p, binding, reason, true)
}

func (h *Hub) sendSignal(p *peer, binding, reason string, closeAfter bool) {
	if p == nil || p.signals == nil || p.conn == nil {
		if p != nil && closeAfter {
			p.cancel()
		}
		return
	}
	data, _ := json.Marshal(map[string]any{"kind": "access_changed", "origin": h.config.Origin,
		"account_id": p.device.AccountID, "device_id": p.device.ID, "binding_id": binding, "reason": reason})
	select {
	case p.signals <- data:
	default:
		if closeAfter {
			p.cancel()
		}
		return
	}
	go func() {
		defer func() {
			<-p.signals
			if closeAfter {
				p.cancel()
			}
		}()
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		_ = p.conn.Write(ctx, websocket.MessageText, data)
	}()
}
func (h *Hub) Shutdown() {
	h.Web.Shutdown()
	h.mu.Lock()
	defer h.mu.Unlock()
	h.closeNotices(func(*NoticeWatch) bool { return true })
	h.closeTransport(func(*transportPeer) bool { return true })
	for p := range h.directories {
		p.cancel()
	}
	for _, p := range h.gateways {
		p.cancel()
	}
	for _, p := range h.mobiles {
		p.cancel()
	}
}
func (h *Hub) Status() (int, int) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.gateways), len(h.mobiles)
}

func (h *Hub) connectionsLocked() int {
	return len(h.gateways) + len(h.mobiles) + len(h.directories) + len(h.transports) + len(h.noticeWatches)
}

func (h *Hub) GatewayOnline(id string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	p := h.gateways[id]
	return p != nil && p.conn != nil && p.ctx.Err() == nil
}

const mobileActiveFor = 45 * time.Second

func (h *Hub) MobileRecentlyActive(id string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	cutoff := time.Now().Add(-mobileActiveFor)
	for _, p := range h.mobiles {
		if p.device.ID == id && p.ctx.Err() == nil && p.lastRead.After(cutoff) {
			return true
		}
	}
	return false
}

func (h *Hub) armMobilePresence(p *peer) {
	p.presence = time.AfterFunc(mobileActiveFor, func() {
		h.mu.Lock()
		defer h.mu.Unlock()
		if p.ctx.Err() != nil {
			return
		}
		if remaining := mobileActiveFor - time.Since(p.lastRead); remaining > 0 {
			p.presence.Reset(remaining)
		} else {
			h.gatewayDirectoryChangedLocked(p.device.AccountID)
		}
	})
}

func (h *Hub) Serve(w http.ResponseWriter, r *http.Request, d store.Device, b store.Binding, token string) {
	if r.Header.Get("Origin") != "" || r.URL.RawQuery != "" {
		http.Error(w, "native clients only", 403)
		return
	}
	if !HasControlProtocol(r) {
		http.Error(w, "protocol_upgrade_required", 426)
		return
	}
	channel, err := security.ID()
	if err != nil {
		http.Error(w, "unavailable", 503)
		return
	}
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	p := &peer{device: d, binding: b, channel: channel, ctx: ctx, cancel: cancel, signals: make(chan []byte, 16), lastRead: time.Now(), web: r.Header.Get("X-Bridge-Web") == "enabled"}
	if d.Role == "gateway" {
		p.directory = make(chan struct{}, 1)
		p.notifications = r.Header.Get("X-Bridge-Notifications") == "bridge-notifications-v1"
	}
	h.mu.Lock()
	if h.connectionsLocked() >= h.config.MaxConnections {
		h.mu.Unlock()
		http.Error(w, "capacity", 429)
		return
	}
	if d.Role == "gateway" {
		if _, removing := h.gatewayRemovals[d.ID]; removing {
			h.mu.Unlock()
			http.Error(w, "gateway_delete_pending", http.StatusConflict)
			return
		}
		if h.gateways[d.ID] != nil {
			h.mu.Unlock()
			http.Error(w, "already_connected", 409)
			return
		}
		h.gateways[d.ID] = p
	} else {
		p.gateway = h.gateways[b.GatewayID]
		count := 0
		for _, old := range h.mobiles {
			if old.binding.ID == b.ID {
				old.cancel()
			}
			if old.binding.GatewayID == b.GatewayID {
				count++
			}
		}
		if count >= h.config.MaxPerGateway {
			h.mu.Unlock()
			http.Error(w, "capacity", 429)
			return
		}
		h.mobiles[channel] = p
	}
	h.mu.Unlock()
	defer h.remove(p)
	// Reservation precedes online authorization to fence concurrent logout/revocation.
	current, err := h.store.Device(ctx, token, d.Role)
	if err != nil || current.ID != d.ID || ctx.Err() != nil {
		http.Error(w, "access_denied", 403)
		return
	}
	if d.Role == "mobile" {
		if _, err = h.store.Binding(ctx, b.ID, d, true); err != nil {
			http.Error(w, "access_denied", 403)
			return
		}
	}
	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{ControlProtocol}, CompressionMode: websocket.CompressionDisabled})
	if err != nil {
		return
	}
	defer conn.CloseNow()
	conn.SetReadLimit(1024)
	h.mu.Lock()
	p.conn = conn
	h.directoryChangedLocked(d.AccountID)
	if d.Role == "mobile" {
		h.armMobilePresence(p)
	}
	h.mu.Unlock()
	var workers sync.WaitGroup
	workers.Add(1)
	go func() { defer workers.Done(); h.review(p, token) }()
	if p.directory != nil {
		workers.Add(1)
		go func() { defer workers.Done(); h.watchGatewayDirectory(p) }()
	}
	defer func() { cancel(); workers.Wait() }()
	// CloseRead services protocol pings and closes on any client application frame.
	<-conn.CloseRead(ctx).Done()
}

func (h *Hub) TransportReady(account, gateway, scope, service string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	p := h.gateways[gateway]
	if p == nil || p.device.AccountID != account || p.conn == nil || (service == store.WebTransportService && !p.web) {
		return
	}
	data, _ := json.Marshal(map[string]string{"kind": "transport_ready", "origin": h.config.Origin, "account_id": account, "device_id": gateway, "scope_id": scope, "service": service})
	select {
	case p.signals <- data:
	default:
		return
	}
	go func() {
		defer func() { <-p.signals }()
		ctx, cancel := context.WithTimeout(p.ctx, 5*time.Second)
		defer cancel()
		_ = p.conn.Write(ctx, websocket.MessageText, data)
	}()
}

func HasControlProtocol(r *http.Request) bool {
	return hasProtocol(r.Header.Values("Sec-WebSocket-Protocol"), ControlProtocol)
}

func hasProtocol(values []string, want string) bool {
	for _, v := range values {
		for _, p := range splitProtocols(v) {
			if p == want {
				return true
			}
		}
	}
	return false
}

func splitProtocols(v string) []string {
	var out []string
	start := 0
	for i := 0; i <= len(v); i++ {
		if i == len(v) || v[i] == ',' {
			s := v[start:i]
			for len(s) > 0 && s[0] == ' ' {
				s = s[1:]
			}
			for len(s) > 0 && s[len(s)-1] == ' ' {
				s = s[:len(s)-1]
			}
			out = append(out, s)
			start = i + 1
		}
	}
	return out
}

func (h *Hub) review(p *peer, token string) {
	timer := time.NewTimer(0)
	defer timer.Stop()
	var expiry time.Time
	for {
		select {
		case <-p.ctx.Done():
			return
		case <-timer.C:
			ctx, cancel := context.WithTimeout(p.ctx, 5*time.Second)
			_, err := h.store.Device(ctx, token, p.device.Role)
			if err == nil {
				var e store.Entitlement
				e, err = h.store.Entitlement(ctx, p.device.AccountID, h.config.Paid())
				if err == nil && !e.Active {
					err = store.ErrDenied
				}
				if err == nil && e.Required && e.ExpiresAt != nil {
					// Database server time is authoritative; use a local monotonic deadline.
					expiry = time.Now().Add(e.ExpiresAt.Sub(e.ServerTime))
				}
			}
			if err == nil && p.device.Role == "mobile" {
				_, err = h.store.Binding(ctx, p.binding.ID, p.device, true)
				if err == nil {
					err = h.TouchInstallation(ctx, p.device)
				}
			}
			cancel()
			if err != nil {
				slog.Info("relay_access_closed", "channel", p.channel, "reason", "access_review_failed")
				// Database/network failures are not authority decisions.
				if errors.Is(err, store.ErrDenied) {
					h.mu.Lock()
					h.signalClose(p, p.binding.ID, "access_expired_or_revoked")
					if p.device.Role == "mobile" {
						h.signal(h.gateways[p.binding.GatewayID], p.binding.ID, "access_expired_or_revoked")
					}
					h.mu.Unlock()
					return
				}
				p.cancel()
				return
			}
			if p.device.Role == "mobile" {
				h.mu.Lock()
				p.lastRead = time.Now()
				h.mu.Unlock()
			}
			next := 30 * time.Second
			if !expiry.IsZero() && time.Until(expiry) < next {
				next = time.Until(expiry)
			}
			timer.Reset(max(next, 0))
		}
	}
}

func (h *Hub) remove(p *peer) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if p.device.Role == "gateway" {
		if h.gateways[p.device.ID] == p {
			delete(h.gateways, p.device.ID)
			h.directoryChangedLocked(p.device.AccountID)
		}
	} else {
		if p.presence != nil {
			p.presence.Stop()
		}
		delete(h.mobiles, p.channel)
		h.gatewayDirectoryChangedLocked(p.device.AccountID)
	}
}

func (h *Hub) WebAvailable(id string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	p := h.gateways[id]
	return p != nil && p.conn != nil && p.ctx.Err() == nil && p.web
}
