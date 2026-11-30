package api

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/mc373906408/codex-mobile-bridge-server/internal/config"
	"github.com/mc373906408/codex-mobile-bridge-server/internal/relay"
	"github.com/mc373906408/codex-mobile-bridge-server/internal/store"
	"github.com/mc373906408/codex-mobile-bridge-server/internal/testutil"
)

func TestGatewayDirectoryEventsUseExistingRelayConnection(t *testing.T) {
	s := testutil.Database(t)
	c := testutil.Config()
	c.Development = true
	c.APNS = config.APNS{TeamID: "test-team", KeyID: "test-key", Topic: "test.bridge", PrivateKey: "test-only"}
	a, err := New(c, s)
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(a)
	t.Cleanup(server.Close)
	t.Cleanup(a.Hub.Shutdown)
	a.Config.Origin = server.URL
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	gateway, phone, binding := testutil.Devices(t, s)
	if _, err = s.Pool.Exec(ctx, "UPDATE installations SET last_seen_at=clock_timestamp()-interval '70 seconds' WHERE id=$1", phone.ID); err != nil {
		t.Fatal(err)
	}
	conn, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(server.URL, "http")+"/v1/ws/gateway", &websocket.DialOptions{
		HTTPHeader:   http.Header{"Authorization": {"Bearer " + gateway.Token}, "X-Bridge-Events": {"directory-v1"}},
		Subprotocols: []string{"bridge-relay-v2"},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer conn.CloseNow()
	events := make(chan string, 8)
	frames := make(chan []byte, 8)
	go func() {
		defer close(events)
		for {
			kind, data, err := conn.Read(ctx)
			if err != nil {
				return
			}
			if kind == websocket.MessageText {
				select {
				case events <- string(data):
				case <-ctx.Done():
					return
				}
			} else {
				select {
				case frames <- data:
				case <-ctx.Done():
					return
				}
			}
		}
	}()
	read := func() {
		t.Helper()
		select {
		case event := <-events:
			if event != `{"kind":"directory_changed"}` {
				t.Fatal("unexpected relay event", event)
			}
		case <-ctx.Done():
			t.Fatal("directory did not invalidate")
		}
	}
	quiet := func() {
		t.Helper()
		select {
		case event := <-events:
			t.Fatal("unexpected idle invalidation", event)
		case <-time.After(80 * time.Millisecond):
		}
	}
	read()
	a.Hub.DirectoryChanged("different-account")
	quiet()
	for turn := range 2 {
		if err := a.Hub.TouchInstallation(ctx, phone); err != nil {
			t.Fatal(err)
		}
		if turn == 0 {
			read()
		} else {
			quiet()
		}
	}
	if _, err = s.Pool.Exec(ctx, "UPDATE installations SET last_seen_at=clock_timestamp()-interval '59 seconds' WHERE id=$1", phone.ID); err != nil {
		t.Fatal(err)
	}
	a.Hub.DirectoryChanged(gateway.AccountID)
	read()
	read()
	items, err := s.DeviceBindings(ctx, gateway)
	if err != nil || len(items) != 1 || items[0].MobileOnline {
		t.Fatalf("directory did not reflect presence expiry: %v, %v", items, err)
	}
	gateways, mobiles := a.Hub.Status()
	if gateways != 1 || mobiles != 0 {
		t.Fatalf("directory notification opened a separate relay: %d, %d", gateways, mobiles)
	}
	endpoint := func(enabled bool) {
		t.Helper()
		payload, err := json.Marshal(store.EndpointInput{BindingID: binding.ID, Platform: "apns", AppID: c.APNS.Topic,
			Token: strings.Repeat("a", 64), Enabled: enabled, Consent: enabled})
		if err != nil {
			t.Fatal(err)
		}
		r, err := http.NewRequestWithContext(ctx, http.MethodPost, server.URL+"/v1/push/endpoints", bytes.NewReader(payload))
		if err != nil {
			t.Fatal(err)
		}
		r.Header.Set("Authorization", "Bearer "+phone.Token)
		r.Header.Set("Content-Type", "application/json")
		res, err := server.Client().Do(r)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		if res.StatusCode != http.StatusOK {
			t.Fatal("endpoint registration failed", res.StatusCode)
		}
	}
	endpoint(true)
	read()
	endpoint(true)
	quiet()
	endpoint(false)
	read()
	endpoint(false)
	quiet()

	mobile, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(server.URL, "http")+"/v1/ws/mobile", &websocket.DialOptions{
		HTTPHeader:   http.Header{"Authorization": {"Bearer " + phone.Token}, "X-Bridge-Binding": {binding.ID}},
		Subprotocols: []string{"bridge-relay-v2"},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer mobile.CloseNow()
	readFrame := func() relay.Frame {
		t.Helper()
		select {
		case data := <-frames:
			frame, err := relay.Decode(data)
			if err != nil || frame.BindingID != binding.ID {
				t.Fatal("invalid binary frame", err)
			}
			return frame
		case <-ctx.Done():
			t.Fatal("missing binary relay frame")
			return relay.Frame{}
		}
	}
	opened := readFrame()
	if opened.Kind != relay.Open {
		t.Fatal("expected a new mobile session")
	}
	read() // Mobile presence arrives on the same gateway WebSocket.
	payload := bytes.Repeat([]byte{1}, 32)
	record, err := (relay.Frame{Kind: relay.Record, BindingID: binding.ID, ChannelID: opened.ChannelID, Payload: payload}).Encode()
	if err != nil {
		t.Fatal(err)
	}
	if err := mobile.Write(ctx, websocket.MessageBinary, record); err != nil {
		t.Fatal(err)
	}
	if got := readFrame(); got.Kind != relay.Record || !bytes.Equal(got.Payload, payload) {
		t.Fatal("directory event interfered with binary relay")
	}
}
