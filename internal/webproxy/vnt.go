package webproxy

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os/exec"
	"strings"
	"time"

	"github.com/coder/websocket"
	"github.com/mc373906408/codex-mobile-bridge-server/internal/security"
	"github.com/mc373906408/codex-mobile-bridge-server/internal/store"
	"github.com/mc373906408/codex-mobile-bridge-server/internal/transport"
)

func peerKey(gateway, session string) string { return gateway + ":" + session }

// Every browser login has a separate VNT group and bounded HTTP mux.
func (h *Hub) ensure(ctx context.Context, principal store.Principal, gateway string) error {
	key := peerKey(gateway, principal.SessionID)
	for {
		h.mu.Lock()
		if p := h.peers[key]; p != nil && p.ready && p.ctx.Err() == nil {
			h.mu.Unlock()
			return nil
		}
		if pending := h.pending[key]; pending != nil {
			h.mu.Unlock()
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-pending:
				continue
			}
		}
		if h.config.VNTHelper == "" || len(h.peers)+len(h.pending) >= h.config.MaxConnections {
			h.mu.Unlock()
			return ErrOffline
		}
		wait := make(chan struct{})
		h.pending[key] = wait
		h.mu.Unlock()
		err := h.open(ctx, principal, gateway, key)
		h.mu.Lock()
		delete(h.pending, key)
		close(wait)
		h.mu.Unlock()
		return err
	}
}

func (h *Hub) open(request context.Context, principal store.Principal, gateway, key string) error {
	scope, err := h.store.WebTransport(request, gateway, principal.SessionID, principal.ID)
	if err != nil {
		return err
	}
	token, err := transport.WebToken(h.store, scope)
	if err != nil {
		return err
	}
	localCredential, err := security.Token()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(h.ctx)
	command := exec.CommandContext(ctx, h.config.VNTHelper)
	stdin, err := command.StdinPipe()
	if err != nil {
		cancel()
		return err
	}
	stdout, err := command.StdoutPipe()
	if err != nil {
		cancel()
		return err
	}
	if err = command.Start(); err != nil {
		cancel()
		return err
	}
	owned := false
	defer func() {
		if !owned {
			cancel()
			stdin.Close()
			_ = command.Wait()
		}
	}()
	settings := transport.Settings(scope, strings.Replace(h.config.Origin, "https://", "wss://", 1)+"/v1/transport/connect", token)
	if err = json.NewEncoder(stdin).Encode(map[string]any{"settings": settings, "local_credential": localCredential}); err != nil {
		return err
	}
	ready := make(chan int, 1)
	go func() {
		scanner := bufio.NewScanner(stdout)
		for scanner.Scan() {
			var value struct {
				Ready bool `json:"ready"`
				Port  int  `json:"local_port"`
			}
			if json.Unmarshal(scanner.Bytes(), &value) == nil && value.Ready {
				select {
				case ready <- value.Port:
				default:
				}
			}
		}
		cancel()
	}()
	var port int
	select {
	case port = <-ready:
	case <-time.After(20 * time.Second):
		return ErrOffline
	case <-request.Done():
		return request.Err()
	case <-ctx.Done():
		return ErrOffline
	}
	if port < 1 || port > 65535 {
		return ErrOffline
	}
	if h.Prepare != nil {
		h.Prepare(scope.AccountID, scope.GatewayID, scope.ID, scope.Service)
	}
	dial, done := context.WithTimeout(request, 25*time.Second)
	defer done()
	localClient := &http.Client{Transport: &http.Transport{DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
		conn, err := (&net.Dialer{}).DialContext(ctx, "tcp", fmt.Sprintf("127.0.0.1:%d", port))
		if err != nil {
			return nil, err
		}
		_ = conn.SetWriteDeadline(time.Now().Add(2 * time.Second))
		written, err := io.WriteString(conn, localCredential)
		_ = conn.SetWriteDeadline(time.Time{})
		if err != nil || written != len(localCredential) {
			conn.Close()
			return nil, io.ErrShortWrite
		}
		return conn, nil
	}}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	conn, _, err := websocket.Dial(dial, fmt.Sprintf("ws://127.0.0.1:%d/bridge-web-vnt", port), &websocket.DialOptions{
		Subprotocols: []string{Protocol}, CompressionMode: websocket.CompressionDisabled, HTTPClient: localClient,
	})
	if err != nil {
		return err
	}
	conn.SetReadLimit(Chunk + 9)
	p := &peer{device: store.Device{ID: gateway, AccountID: principal.ID, SessionID: scope.GatewaySession}, browserSession: principal.SessionID, conn: conn, ctx: ctx, cancel: cancel, ready: true, streams: make(map[uint64]*stream)}
	h.mu.Lock()
	h.peers[key] = p
	h.mu.Unlock()
	// Publication precedes recheck so explicit logout closes this exact peer.
	if _, err = h.store.WebClientDeadline(request, principal.SessionID, principal.ID); err != nil {
		cancel()
	}
	owned = true
	go h.servePeer(key, p)
	go func() { <-ctx.Done(); stdin.Close(); _ = command.Wait() }()
	go func() {
		defer cancel()
		ticker := time.NewTicker(20 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
			check, stop := context.WithTimeout(ctx, 5*time.Second)
			current, e := h.store.WebTransport(check, gateway, principal.SessionID, principal.ID)
			if e == nil && current.Generation != scope.Generation {
				e = store.ErrDenied
			}
			if e == nil {
				var entitlement store.Entitlement
				entitlement, e = h.store.Entitlement(check, principal.ID, h.config.Paid())
				if e == nil && !entitlement.Active {
					e = store.ErrDenied
				}
			}
			if e == nil {
				e = conn.Ping(check)
			}
			stop()
			if e != nil {
				return
			}
		}
	}()
	return err
}

func (h *Hub) servePeer(key string, p *peer) {
	defer p.cancel()
	defer p.conn.CloseNow()
	defer func() {
		h.mu.Lock()
		defer h.mu.Unlock()
		if h.peers[key] == p {
			delete(h.peers, key)
		}
		for _, stream := range p.streams {
			stream.cancel()
		}
	}()
	h.read(p)
}
