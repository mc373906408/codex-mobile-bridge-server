package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/mc373906408/codex-mobile-bridge-server/internal/testutil"
)

func TestRetiredBootstrapRequiresUpgrade(t *testing.T) {
	c := testutil.Config()
	a, err := New(c, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Hub.Shutdown()
	response := webRequest(t, a, "GET", "/v1/p2p/bootstrap", nil, nil)
	expectStatus(t, response, 426, "protocol_upgrade_required")
}

func TestP2PDirectoryDistinguishesOfflineFromDenied(t *testing.T) {
	s := testutil.Database(t)
	c := testutil.Config()
	a, err := New(c, s)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a.Hub.Shutdown)
	gateway, mobile, binding := testutil.Devices(t, s)
	headers := map[string]string{"Authorization": "Bearer " + mobile.Token}
	read := func(want bool) {
		t.Helper()
		response := webRequest(t, a, "GET", "/v1/mobile/bindings", nil, headers)
		expectStatus(t, response, 200, "")
		var body struct {
			Bindings []struct {
				Allowed bool `json:"access_allowed"`
				Online  bool `json:"gateway_online"`
			} `json:"bindings"`
			Access struct {
				Origin  string `json:"origin"`
				Account string `json:"account_id"`
				Device  string `json:"device_id"`
			} `json:"access"`
		}
		if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		if len(body.Bindings) != 1 || body.Bindings[0].Allowed != want || body.Bindings[0].Online {
			t.Fatal("offline presence replaced authority", response.Body.String())
		}
		if body.Access.Origin != c.Origin || body.Access.Account != gateway.AccountID || body.Access.Device != mobile.ID {
			t.Fatal("unscoped authority")
		}
	}
	read(true)
	path := "/v1/transport/gateway/" + binding.ID
	expectStatus(t, webRequest(t, a, "POST", path, nil, map[string]string{"Authorization": "Bearer " + gateway.Token}), 200, "")
	expectStatus(t, webRequest(t, a, "POST", path, nil, headers), 403, "")
	_, err = s.Pool.Exec(context.Background(), "UPDATE sessions SET revoked_at=clock_timestamp() WHERE id=$1", gateway.SessionID)
	if err != nil {
		t.Fatal(err)
	}
	read(false)
}

func TestP2PControlSignalArrivesBeforeRevocationClosesSocket(t *testing.T) {
	s := testutil.Database(t)
	c := testutil.Config()
	c.Development = true
	a, err := New(c, s)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a.Hub.Shutdown)
	server := httptest.NewServer(a)
	t.Cleanup(server.Close)
	a.Config.Origin = server.URL
	gateway, _, _ := testutil.Devices(t, s)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	socket, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(server.URL, "http")+"/v1/ws/gateway", &websocket.DialOptions{
		Subprotocols: []string{"bridge-control-v1"}, HTTPHeader: http.Header{
			"Authorization": {"Bearer " + gateway.Token}, "X-Bridge-Control": {"access-v1"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer socket.CloseNow()
	a.Hub.CloseAccount(gateway.AccountID)
	kind, payload, err := socket.Read(ctx)
	if err != nil || kind != websocket.MessageText {
		t.Fatal("signal lost before close", err)
	}
	var signal map[string]any
	if json.Unmarshal(payload, &signal) != nil || signal["kind"] != "access_changed" || signal["account_id"] != gateway.AccountID || signal["device_id"] != gateway.ID {
		t.Fatal("incorrect signal scope")
	}
	if _, _, err = socket.Read(ctx); err == nil {
		t.Fatal("revoked relay still open")
	}
}
