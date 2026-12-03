package relay

import (
	"github.com/mc373906408/codex-mobile-bridge-server/internal/config"
	"github.com/mc373906408/codex-mobile-bridge-server/internal/store"
	"net/http/httptest"
	"testing"
)

func TestOldBusinessRelayRequiresUpgrade(t *testing.T) {
	h := New(nil, config.Config{MaxConnections: 16})
	for _, protocol := range []string{"", "bridge-relay-v2", "bridge-p2p-v1"} {
		r := httptest.NewRequest("GET", "/v1/ws/gateway", nil)
		r.Header.Set("Sec-WebSocket-Protocol", protocol)
		w := httptest.NewRecorder()
		h.Serve(w, r, store.Device{Role: "gateway"}, store.Binding{}, "")
		if w.Code != 426 {
			t.Fatalf("%q: status=%d", protocol, w.Code)
		}
	}
}
