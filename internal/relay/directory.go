package relay

import (
	"context"
	"net/http"
	"time"

	"github.com/coder/websocket"
	"github.com/mc373906408/codex-mobile-bridge-server/internal/store"
)

type directoryPeer struct {
	device  store.Device
	cancel  context.CancelFunc
	changed chan struct{}
}

// A single pending invalidation is enough: the phone reads authoritative state.
func (h *Hub) DirectoryChanged(account string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.directoryChangedLocked(account)
}

func (h *Hub) GatewayDirectoryChanged(account string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.gatewayDirectoryChangedLocked(account)
}

func (h *Hub) directoryChangedLocked(account string) {
	for p := range h.directories {
		if p.device.AccountID == account {
			select {
			case p.changed <- struct{}{}:
			default:
			}
		}
	}
	h.gatewayDirectoryChangedLocked(account)
}

func (h *Hub) gatewayDirectoryChangedLocked(account string) {
	for _, p := range h.gateways {
		if p.device.AccountID == account && p.directory != nil {
			select {
			case p.directory <- struct{}{}:
			default:
			}
		}
	}
}

func (h *Hub) TouchInstallation(ctx context.Context, d store.Device) error {
	online, err := h.store.TouchInstallation(ctx, d)
	if err == nil && online {
		h.GatewayDirectoryChanged(d.AccountID)
	}
	return err
}

func (h *Hub) watchGatewayDirectory(p *peer) {
	var previous *time.Time
	timer := time.NewTimer(time.Hour)
	timer.Stop()
	defer timer.Stop()
	var deadline <-chan time.Time
	for {
		changed := false
		select {
		case <-p.ctx.Done():
			return
		case <-p.directory:
			changed = true
		case <-deadline:
		}
		lookup, cancel := context.WithTimeout(p.ctx, 5*time.Second)
		now, wait, expired, err := h.store.GatewayDirectoryDeadline(lookup, p.device, previous)
		cancel()
		if err != nil {
			wait = 5 * time.Second
		} else {
			previous = &now
		}
		if changed || expired {
			write, finish := context.WithTimeout(p.ctx, 5*time.Second)
			err = p.conn.Write(write, websocket.MessageText, []byte(`{"kind":"directory_changed"}`))
			finish()
			if err != nil {
				p.cancel()
				return
			}
		}
		timer.Stop()
		deadline = nil
		if wait > 0 {
			timer.Reset(wait)
			deadline = timer.C
		}
	}
}

func (h *Hub) ServeDirectory(w http.ResponseWriter, r *http.Request, d store.Device, token string) {
	if r.Header.Get("Origin") != "" || r.URL.RawQuery != "" {
		http.Error(w, "native clients only", http.StatusForbidden)
		return
	}
	if !hasProtocol(r.Header.Values("Sec-WebSocket-Protocol"), "bridge-directory-v1") {
		http.Error(w, "protocol_upgrade_required", http.StatusUpgradeRequired)
		return
	}
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	p := &directoryPeer{device: d, cancel: cancel, changed: make(chan struct{}, 1)}
	h.mu.Lock()
	if len(h.gateways)+len(h.mobiles)+len(h.directories)+len(h.transports) >= h.config.MaxConnections {
		h.mu.Unlock()
		http.Error(w, "capacity reached", http.StatusTooManyRequests)
		return
	}
	for old := range h.directories {
		if old.device.ID == d.ID {
			old.cancel()
		}
	}
	h.directories[p] = struct{}{}
	h.mu.Unlock()
	defer func() { h.mu.Lock(); delete(h.directories, p); h.mu.Unlock() }()
	// Register before rechecking so logout/revocation cannot race registration.
	if _, err := h.store.Device(ctx, token, "mobile"); err != nil {
		http.Error(w, "access denied", http.StatusForbidden)
		return
	}
	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{"bridge-directory-v1"}, CompressionMode: websocket.CompressionDisabled})
	if err != nil {
		return
	}
	defer conn.CloseNow()
	conn.SetReadLimit(1024)
	ctx = conn.CloseRead(ctx)
	review := time.NewTimer(0)
	defer review.Stop()
	var active *bool
	var expiry <-chan time.Time
	var expiration *time.Timer
	defer func() {
		if expiration != nil {
			expiration.Stop()
		}
	}()
	select {
	case p.changed <- struct{}{}:
	default:
	}
	for {
		select {
		case <-ctx.Done():
			return
		case <-p.changed:
			// Expiring pending pairing is a timed state change, not a directory poll.
			lookup, finish := context.WithTimeout(ctx, 5*time.Second)
			deadline, err := h.store.DirectoryDeadline(lookup, d)
			finish()
			if err != nil {
				return
			}
			if expiration != nil {
				expiration.Stop()
			}
			expiry = nil
			if deadline > 0 {
				expiration = time.NewTimer(deadline)
				expiry = expiration.C
			}
			writeCtx, done := context.WithTimeout(ctx, 5*time.Second)
			err = conn.Write(writeCtx, websocket.MessageText, []byte(`{"kind":"changed"}`))
			done()
			if err != nil {
				return
			}
		case <-expiry:
			expiry = nil
			select {
			case p.changed <- struct{}{}:
			default:
			}
		case <-review.C:
			check, done := context.WithTimeout(ctx, 5*time.Second)
			_, err := h.store.Device(check, token, "mobile")
			if err == nil {
				err = h.TouchInstallation(check, d)
			}
			var e store.Entitlement
			if err == nil {
				e, err = h.store.Entitlement(check, d.AccountID, h.config.Paid())
			}
			if err == nil {
				err = conn.Ping(check)
			}
			done()
			if err != nil {
				return
			}
			if active != nil && *active != e.Active {
				select {
				case p.changed <- struct{}{}:
				default:
				}
			}
			value := e.Active
			active = &value
			next := 30 * time.Second
			if e.Active && e.Required && e.ExpiresAt != nil {
				next = min(next, max(time.Millisecond, e.ExpiresAt.Sub(e.ServerTime)))
			}
			review.Reset(next)
		}
	}
}
