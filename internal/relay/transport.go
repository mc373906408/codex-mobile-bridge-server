package relay

import (
	"context"
	"github.com/mc373906408/codex-mobile-bridge-server/internal/store"
)

type transportPeer struct {
	scope  store.TransportScope
	device store.Device
	cancel context.CancelFunc
}

func (h *Hub) ReserveTransport(scope store.TransportScope, device store.Device, cancel context.CancelFunc) (func(), bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.gateways)+len(h.mobiles)+len(h.directories)+len(h.transports) >= h.config.MaxConnections {
		return nil, false
	}
	count := 0
	for link := range h.transports {
		if link.scope.ID == scope.ID && link.scope.Generation == scope.Generation && link.scope.Role == scope.Role {
			return nil, false
		}
		if link.scope.GatewayID == scope.GatewayID {
			count++
		}
	}
	if count >= 2*h.config.MaxPerGateway {
		return nil, false
	}
	link := &transportPeer{scope: scope, device: device, cancel: cancel}
	h.transports[link] = struct{}{}
	return func() { h.mu.Lock(); delete(h.transports, link); h.mu.Unlock() }, true
}

func (h *Hub) closeTransport(match func(*transportPeer) bool) {
	for link := range h.transports {
		if match(link) {
			link.cancel()
		}
	}
}
