package relay

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/mc373906408/codex-mobile-bridge-server/internal/config"
	"github.com/mc373906408/codex-mobile-bridge-server/internal/store"
)

func TestOfflineGatewayRemovalFencesReconnectAndReleasesAfterFailure(t *testing.T) {
	h := New(nil, config.Config{MaxConnections: 16})
	const id = "00000000-0000-4000-8000-000000000001"
	failure := errors.New("synthetic database rollback")
	err := h.RevokeOfflineGateway(id, func() error {
		if err := h.RevokeOfflineGateway(id, func() error {
			t.Fatal("concurrent deletion entered the same gateway")
			return nil
		}); !errors.Is(err, ErrGatewayRemovalPending) {
			t.Fatal("missing deletion reservation", err)
		}
		// Another device can mutate while this callback is waiting on the DB.
		if err := h.RevokeOfflineGateway("other", func() error { return nil }); err != nil {
			t.Fatal(err)
		}
		r := httptest.NewRequest(http.MethodGet, "/v1/ws/gateway", nil)
		r.Header.Set("Sec-WebSocket-Protocol", ControlProtocol)
		w := httptest.NewRecorder()
		h.Serve(w, r, store.Device{ID: id, Role: "gateway"}, store.Binding{}, "unused")
		if w.Code != http.StatusConflict || w.Body.String() != "gateway_delete_pending\n" {
			t.Fatalf("reconnect entered deletion: status=%d body=%s", w.Code, w.Body.String())
		}
		return failure
	})
	if !errors.Is(err, failure) {
		t.Fatal("database failure was hidden", err)
	}
	if err = h.RevokeOfflineGateway(id, func() error { return nil }); err != nil {
		t.Fatal("failed deletion retained its reservation", err)
	}
	if len(h.gatewayRemovals) != 0 || len(h.gateways) != 0 {
		t.Fatal("deletion leaked a connection reservation")
	}
}

func TestOfflineGatewayRemovalRejectsEvenAnIncompleteControlHandshake(t *testing.T) {
	h := New(nil, config.Config{MaxConnections: 16})
	h.gateways["connecting"] = &peer{}
	err := h.RevokeOfflineGateway("connecting", func() error {
		t.Fatal("reserved gateway was deleted before its handshake completed")
		return nil
	})
	if !errors.Is(err, ErrGatewayOnline) || len(h.gatewayRemovals) != 0 {
		t.Fatal("control admission did not exclude deletion", err)
	}
}
