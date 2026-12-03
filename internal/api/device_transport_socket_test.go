package api

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/mc373906408/codex-mobile-bridge-server/internal/store"
	"github.com/mc373906408/codex-mobile-bridge-server/internal/testutil"
)

func dialDeviceControl(t *testing.T, ctx context.Context, origin string, device store.Device, binding string) *websocket.Conn {
	t.Helper()
	headers := http.Header{"Authorization": {"Bearer " + device.Token}}
	if binding != "" {
		headers.Set("X-Bridge-Binding", binding)
	}
	role := "gateway"
	if binding != "" {
		role = "mobile"
	}
	conn, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(origin, "http")+"/v1/ws/"+role,
		&websocket.DialOptions{HTTPHeader: headers, Subprotocols: []string{"bridge-control-v1"}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.CloseNow() })
	return conn
}

func readDeviceSignal(t *testing.T, ctx context.Context, conn *websocket.Conn, signal, field, id string) {
	t.Helper()
	for {
		kind, raw, err := conn.Read(ctx)
		if err != nil || kind != websocket.MessageText {
			t.Fatal("control event unavailable", err)
		}
		var data map[string]string
		if err := json.Unmarshal(raw, &data); err != nil {
			t.Fatal(err)
		}
		if data["kind"] == "directory_changed" && signal != "directory_changed" {
			continue
		}
		if data["kind"] != signal || data[field] != id {
			t.Fatalf("unexpected control event: %s (%s)", data["kind"], data[field])
		}
		return
	}
}

func deviceTransport(t *testing.T, app *Server, role, id string, device store.Device, status int) (store.TransportScope, store.Binding) {
	t.Helper()
	res := webRequest(t, app, "POST", "/v1/transport/"+role+"/"+id, nil,
		map[string]string{"Authorization": "Bearer " + device.Token})
	if res.Code != status {
		t.Fatalf("transport admission: got HTTP %d; want %d", res.Code, status)
	}
	var value struct {
		Protocol string               `json:"protocol"`
		Settings store.TransportScope `json:"settings"`
		Binding  store.Binding        `json:"binding"`
	}
	if status == http.StatusOK {
		if err := json.Unmarshal(res.Body.Bytes(), &value); err != nil || value.Protocol != "vnt-v1" ||
			value.Settings.Role != role || value.Settings.ID != id || value.Settings.Generation < 1 {
			t.Fatal("invalid transport settings", err)
		}
	}
	return value.Settings, value.Binding
}

func TestPendingTransportScopesIsolateBindingsAndCloseOnlyTheDisabledPhone(t *testing.T) {
	s := testutil.Database(t)
	c := testutil.Config()
	c.Development = true
	app, err := New(c, s)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Hub.Shutdown)
	server := httptest.NewServer(app)
	app.Config.Origin = server.URL
	t.Cleanup(server.Close)
	p, _ := testutil.Principal(t, s, testutil.Account(t, s, "transport-directory"))
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	g, err := s.Enroll(ctx, p, "gateway", "", "Desktop", append([]byte{1}, make([]byte, 31)...), 8)
	if err != nil {
		t.Fatal(err)
	}
	gateway := dialDeviceControl(t, ctx, server.URL, g, "")
	phones := make([]store.Device, 2)
	bindings := make([]store.Binding, 2)
	scopes := make([]store.TransportScope, 2)
	controls := make([]*websocket.Conn, 2)
	for i := range phones {
		phones[i], err = s.Enroll(ctx, p, "mobile", "", "Phone", append([]byte{byte(i + 2)}, make([]byte, 31)...), 16)
		if err != nil {
			t.Fatal(err)
		}
		bindings[i], err = s.StartPairing(ctx, phones[i], g.ID, g.PublicKey, "", false)
		if err != nil {
			t.Fatal(err)
		}
		id := bindings[i].ID
		controls[i] = dialDeviceControl(t, ctx, server.URL, phones[i], id)
		var pending store.Binding
		scopes[i], pending = deviceTransport(t, app, "mobile", id, phones[i], 200)
		readDeviceSignal(t, ctx, gateway, "transport_ready", "scope_id", id)
		peer, _ := deviceTransport(t, app, "gateway", id, g, 200)
		if pending.Status != "pending" || !bytes.Equal(pending.MobilePublicKey, phones[i].PublicKey) ||
			peer.Group != scopes[i].Group || peer.Secret != scopes[i].Secret || peer.Node != scopes[i].Peer || peer.Peer != scopes[i].Node {
			t.Fatal("wrong pending identity or VNT counterpart")
		}
	}
	if scopes[0].Group == scopes[1].Group || scopes[0].Secret == scopes[1].Secret {
		t.Fatal("bindings shared a VNT group or password")
	}
	deviceTransport(t, app, "mobile", bindings[0].ID, phones[1], 403)
	id := bindings[0].ID
	active, err := s.ConfirmPairing(ctx, id, g, phones[0].PublicKey, bindings[0].AccessRevision, false, "")
	if err != nil {
		t.Fatal(err)
	}
	scope, _ := deviceTransport(t, app, "mobile", id, phones[0], 200)
	readDeviceSignal(t, ctx, gateway, "transport_ready", "scope_id", id)
	if scope.Generation <= scopes[0].Generation || scope.Group == scopes[0].Group {
		t.Fatal("pair approval reused the pending generation")
	}
	body := map[string]any{"allowed": false, "expected_revision": active.AccessRevision,
		"mobile_public_key": base64.StdEncoding.EncodeToString(phones[0].PublicKey)}
	expectStatus(t, webRequest(t, app, "POST", "/v1/gateway/bindings/"+id+"/access", body,
		map[string]string{"Authorization": "Bearer " + g.Token}), 200, "")
	readDeviceSignal(t, ctx, gateway, "access_changed", "binding_id", id)
	readDeviceSignal(t, ctx, controls[0], "access_changed", "binding_id", id)
	if _, _, err := controls[0].Read(ctx); err == nil || ctx.Err() != nil {
		t.Fatal("disabled control socket did not close promptly", err)
	}
	deviceTransport(t, app, "mobile", id, phones[0], 403)
	unchanged, _ := deviceTransport(t, app, "mobile", bindings[1].ID, phones[1], 200)
	readDeviceSignal(t, ctx, gateway, "transport_ready", "scope_id", bindings[1].ID)
	if unchanged != scopes[1] || !app.Hub.MobileRecentlyActive(phones[1].ID) {
		t.Fatal("disabling one phone interrupted the other binding")
	}
}

func TestAdministratorTransportRevocationsAreScoped(t *testing.T) {
	s := testutil.Database(t)
	app, _, tokens, _ := managementFixture(t, s)
	app.Config.Development = true
	server := httptest.NewServer(app)
	app.Config.Origin = server.URL
	t.Cleanup(server.Close)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	owner := testutil.Account(t, s, "admin-transport-owner")
	gp, _ := testutil.Principal(t, s, owner)
	g, err := s.Enroll(ctx, gp, "gateway", "", "Desktop", append([]byte{1}, make([]byte, 31)...), 8)
	if err != nil {
		t.Fatal(err)
	}
	gateway := dialDeviceControl(t, ctx, server.URL, g, "")
	var phones [2]store.Device
	var bindings [2]store.Binding
	var controls [2]*websocket.Conn
	for i := range phones {
		p, _ := testutil.Principal(t, s, owner)
		phones[i], err = s.Enroll(ctx, p, "mobile", "", "Phone", append([]byte{byte(i + 2)}, make([]byte, 31)...), 16)
		if err != nil {
			t.Fatal(err)
		}
		bindings[i], err = s.StartPairing(ctx, phones[i], g.ID, g.PublicKey, "", false)
		if err != nil {
			t.Fatal(err)
		}
		controls[i] = dialDeviceControl(t, ctx, server.URL, phones[i], bindings[i].ID)
		deviceTransport(t, app, "mobile", bindings[i].ID, phones[i], 200)
		readDeviceSignal(t, ctx, gateway, "transport_ready", "scope_id", bindings[i].ID)
	}
	headers := map[string]string{"Authorization": "Bearer " + tokens.Access}
	base := "/v1/admin/users/" + owner.ID
	for i, path := range []string{"/installations/" + phones[0].ID, "/sessions/" + phones[1].SessionID} {
		expectStatus(t, webRequest(t, app, "DELETE", base+path, nil, headers), 200, "")
		readDeviceSignal(t, ctx, gateway, "access_changed", "binding_id", bindings[i].ID)
		readDeviceSignal(t, ctx, controls[i], "access_changed", "binding_id", bindings[i].ID)
		if _, _, err := controls[i].Read(ctx); err == nil || ctx.Err() != nil {
			t.Fatal("revoked control socket did not close promptly", err)
		}
		deviceTransport(t, app, "mobile", bindings[i].ID, phones[i], 403)
		if i == 0 {
			deviceTransport(t, app, "mobile", bindings[1].ID, phones[1], 200)
			readDeviceSignal(t, ctx, gateway, "transport_ready", "scope_id", bindings[1].ID)
		}
	}
}

func TestControlSocketRejectsOldBusinessFrames(t *testing.T) {
	s := testutil.Database(t)
	c := testutil.Config()
	c.Development = true
	app, err := New(c, s)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Hub.Shutdown)
	server := httptest.NewServer(app)
	app.Config.Origin = server.URL
	t.Cleanup(server.Close)
	g, m, b := testutil.Devices(t, s)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	gateway := dialDeviceControl(t, ctx, server.URL, g, "")
	mobile := dialDeviceControl(t, ctx, server.URL, m, b.ID)
	if err := mobile.Write(ctx, websocket.MessageBinary, []byte("retired business data")); err != nil {
		t.Fatal(err)
	}
	if _, _, err := mobile.Read(ctx); websocket.CloseStatus(err) != websocket.StatusPolicyViolation {
		t.Fatal("control-only socket accepted application data", err)
	}
	deviceTransport(t, app, "mobile", b.ID, m, 200)
	readDeviceSignal(t, ctx, gateway, "transport_ready", "scope_id", b.ID)
}
