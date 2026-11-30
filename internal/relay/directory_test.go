package relay

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/mc373906408/codex-mobile-bridge-server/internal/config"
	"github.com/mc373906408/codex-mobile-bridge-server/internal/store"
)

func TestDirectoryUsesTheExistingConnectionBudget(t *testing.T) {
	for _, occupied := range []string{"gateway", "mobile", "directory"} {
		t.Run(occupied, func(t *testing.T) {
			h := New(nil, config.Config{MaxConnections: 1})
			switch occupied {
			case "gateway":
				h.gateways["fixture"] = &peer{}
			case "mobile":
				h.mobiles["fixture"] = &peer{}
			case "directory":
				h.directories[&directoryPeer{}] = struct{}{}
			}
			r := httptest.NewRequest("GET", "/v1/ws/directory", nil)
			r.Header.Set("Sec-WebSocket-Protocol", "bridge-directory-v1")
			w := httptest.NewRecorder()
			h.ServeDirectory(w, r, store.Device{}, "")
			if w.Code != http.StatusTooManyRequests {
				t.Fatal("connection budget was bypassed", w.Code)
			}
		})
	}
}

func TestDirectoryInvalidationsAreScopedAndCoalesced(t *testing.T) {
	h := &Hub{directories: make(map[*directoryPeer]struct{})}
	a := &directoryPeer{device: store.Device{AccountID: "a"}, changed: make(chan struct{}, 1)}
	b := &directoryPeer{device: store.Device{AccountID: "b"}, changed: make(chan struct{}, 1)}
	h.directories[a], h.directories[b] = struct{}{}, struct{}{}
	for range 1000 {
		h.DirectoryChanged("a")
	}
	if len(a.changed) != 1 || len(b.changed) != 0 {
		t.Fatal("unbounded or cross-account invalidation")
	}
	<-a.changed
	h.DirectoryChanged("a")
	if len(a.changed) != 1 {
		t.Fatal("later changes lost")
	}
}

func TestDirectoryShutdownCancelsSubscribers(t *testing.T) {
	h := New(nil, config.Config{MaxConnections: 32})
	ctx, cancel := context.WithCancel(context.Background())
	h.directories[&directoryPeer{cancel: cancel}] = struct{}{}
	h.Shutdown()
	if ctx.Err() == nil {
		t.Fatal("directory leaked on shutdown")
	}
}
