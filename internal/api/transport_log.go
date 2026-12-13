package api

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"regexp"
	"strings"
	"time"

	"github.com/coder/websocket"
	"github.com/mc373906408/codex-mobile-bridge-server/internal/security"
	"github.com/mc373906408/codex-mobile-bridge-server/internal/store"
)

var requestIDPattern = regexp.MustCompile(`^[a-f0-9]{32}$`)

func (a *Server) transportRequestID(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	peer, parseErr := netip.ParseAddr(host)
	values := r.Header.Values("X-Request-ID")
	if err == nil && parseErr == nil && a.trustedProxy(peer.Unmap()) && len(values) == 1 && requestIDPattern.MatchString(values[0]) {
		return values[0]
	}
	id, _ := security.ID()
	return strings.ReplaceAll(id, "-", "")
}

func transportErrorClass(err error) string {
	switch {
	case err == nil:
		return "none"
	case errors.Is(err, context.Canceled):
		return "cancelled"
	case errors.Is(err, context.DeadlineExceeded):
		return "timeout"
	case errors.Is(err, store.ErrDenied):
		return "access_denied"
	case errors.Is(err, store.ErrConflict):
		return "state_conflict"
	case websocket.CloseStatus(err) != -1:
		return "websocket_closed"
	default:
		return "io_or_protocol"
	}
}

type transportLog struct {
	logger *slog.Logger
	start  time.Time
}

func (a *Server) newTransportLog(r *http.Request) transportLog {
	role, scope := r.Header.Get("X-Bridge-Role"), r.Header.Get("X-Bridge-Scope")
	if role != "mobile" && role != "gateway" && role != "web" {
		role = "unknown"
	}
	if validID(scope) != nil {
		scope = ""
	}
	return transportLog{logger: slog.Default().With("request_id", a.transportRequestID(r), "role", role, "scope", scope), start: time.Now()}
}

func (l transportLog) stage(stage string, err error, values ...any) {
	fields := []any{"stage", stage, "elapsed_ms", time.Since(l.start).Milliseconds(), "error_class", transportErrorClass(err)}
	if code := websocket.CloseStatus(err); code != -1 {
		fields = append(fields, "close_code", int(code))
	}
	l.logger.Info("transport_connection", append(fields, values...)...)
}
