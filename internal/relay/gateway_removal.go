package relay

import "errors"

var ErrGatewayOnline = errors.New("gateway_online")
var ErrGatewayRemovalPending = errors.New("gateway_delete_pending")

// RevokeOfflineGateway fences control admission until the authorized database
// mutation finishes. A connection reservation counts even before its handshake.
// The callback runs without Hub.mu so other devices and revocations can proceed.
func (h *Hub) RevokeOfflineGateway(id string, revoke func() error) error {
	h.mu.Lock()
	if h.gateways[id] != nil {
		h.mu.Unlock()
		return ErrGatewayOnline
	}
	if _, pending := h.gatewayRemovals[id]; pending {
		h.mu.Unlock()
		return ErrGatewayRemovalPending
	}
	h.gatewayRemovals[id] = struct{}{}
	h.mu.Unlock()
	defer func() {
		h.mu.Lock()
		delete(h.gatewayRemovals, id)
		h.mu.Unlock()
	}()
	return revoke()
}
