package api

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/mc373906408/codex-mobile-bridge-server/internal/config"
)

func TestTransportLogUsesOnlyTrustedBoundedRequestIDs(t *testing.T) {
	a := &Server{Config: config.Config{TrustedProxies: []netip.Prefix{netip.MustParsePrefix("172.30.74.3/32")}}}
	id := strings.Repeat("a", 32)
	for _, peer := range []string{"172.30.74.3:1234", "198.51.100.1:1234"} {
		r := httptest.NewRequest("GET", "https://bridge.example.test/v1/transport/connect?token=private", nil)
		r.RemoteAddr = peer
		r.Header.Set("X-Request-ID", id)
		got := a.transportRequestID(r)
		if !requestIDPattern.MatchString(got) || (got == id) != strings.HasPrefix(peer, "172.30.74.3:") {
			t.Fatal("request ID did not honor proxy trust")
		}
		r.Header.Add("X-Request-ID", strings.Repeat("b", 32))
		if a.transportRequestID(r) == id {
			t.Fatal("multiple request IDs were accepted")
		}
	}
}

func TestTransportLogDoesNotEmitRawErrors(t *testing.T) {
	var output bytes.Buffer
	trace := transportLog{logger: slog.New(slog.NewJSONHandler(&output, nil)), start: time.Now()}
	trace.stage("upstream_connect_failed", errors.New("Bearer private-token https://host/?secret=private-query"))
	trace.stage("read_end", context.DeadlineExceeded)
	if strings.Contains(output.String(), "private-") || !strings.Contains(output.String(), `"error_class":"timeout"`) {
		t.Fatal("diagnostic emitted private error details or lost category")
	}
}
