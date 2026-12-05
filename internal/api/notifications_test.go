package api

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/mc373906408/codex-mobile-bridge-server/internal/relay"
	"github.com/mc373906408/codex-mobile-bridge-server/internal/security"
	"github.com/mc373906408/codex-mobile-bridge-server/internal/testutil"
)

func TestNotificationFeedUsesNoTransportAndFencesActiveBinding(t *testing.T) {
	s := testutil.Database(t)
	gateway, phone, binding := testutil.Devices(t, s)
	c := testutil.Config()
	c.Development = true
	app, err := New(c, s)
	if err != nil {
		t.Fatal(err)
	}
	host := httptest.NewServer(app)
	defer host.Close()
	defer app.Hub.Shutdown()
	app.Config.Origin = host.URL
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	ws, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(host.URL, "http")+"/v1/ws/gateway", &websocket.DialOptions{
		HTTPHeader:   http.Header{"Authorization": {"Bearer " + gateway.Token}, "X-Bridge-Notifications": {"bridge-notifications-v1"}},
		Subprotocols: []string{relay.ControlProtocol},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer ws.CloseNow()
	readDeviceSignal(t, ctx, ws, "directory_changed", "kind", "directory_changed")
	mobileAuth := map[string]string{"Authorization": "Bearer " + phone.Token}
	gatewayAuth := map[string]string{"Authorization": "Bearer " + gateway.Token}
	notice := "/v1/notifications/" + binding.ID
	watch, err := http.NewRequestWithContext(ctx, "GET", host.URL+notice+"/events", nil)
	if err != nil {
		t.Fatal(err)
	}
	watch.Header.Set("Authorization", mobileAuth["Authorization"])
	res, err := host.Client().Do(watch)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	stream := bufio.NewReader(res.Body)
	readChange := func() {
		t.Helper()
		if line, err := stream.ReadString('\n'); line != "data: changed\n" || err != nil {
			t.Fatalf("notification change unavailable: %q %v", line, err)
		}
		if line, err := stream.ReadString('\n'); line != "\n" || err != nil {
			t.Fatal("invalid SSE boundary", err)
		}
	}
	readChange()
	expectStatus(t, webRequest(t, app, "POST", "/v1/gateway/notifications/changed", map[string]any{"binding_ids": []string{binding.ID}}, gatewayAuth), 200, "")
	readChange()
	requestID, _ := security.ID()
	readRequest := func(id, operation string) {
		t.Helper()
		for {
			kind, raw, err := ws.Read(ctx)
			if err != nil || kind != websocket.MessageText {
				t.Fatal("notification request unavailable", err)
			}
			var value map[string]any
			if err := json.Unmarshal(raw, &value); err != nil {
				t.Fatal(err)
			}
			if value["kind"] == "directory_changed" {
				continue
			}
			if value["kind"] != "notification_request" || value["request_id"] != id || value["operation"] != operation || value["binding_id"] != binding.ID {
				t.Fatal("wrong notification dispatch")
			}
			return
		}
	}
	input := map[string]string{"request_id": requestID}
	otherPrincipal, _ := testutil.Principal(t, s, testutil.Account(t, s, "notice-other"))
	other, err := s.Enroll(ctx, otherPrincipal, "mobile", "", "Other", append([]byte{3}, make([]byte, 31)...), 16)
	if err != nil {
		t.Fatal(err)
	}
	expectStatus(t, webRequest(t, app, "POST", notice+"/snapshot", input, map[string]string{"Authorization": "Bearer " + other.Token}), 403, "")
	expectStatus(t, webRequest(t, app, "POST", notice+"/snapshot", input, nil), 401, "")
	expectStatus(t, webRequest(t, app, "POST", notice+"/read", input, mobileAuth), 400, "invalid_notification_ciphertext")
	result := make(chan *httptest.ResponseRecorder, 1)
	go func() { result <- webRequest(t, app, "POST", notice+"/snapshot", input, mobileAuth) }()
	readRequest(requestID, "snapshot")
	ciphertext := base64.StdEncoding.EncodeToString(make([]byte, 69))
	answer := relay.NoticeResult{Status: 200, Ciphertext: ciphertext}
	reply := "/v1/gateway/notifications/" + binding.ID + "/reply/" + requestID
	expectStatus(t, webRequest(t, app, "POST", reply, answer, gatewayAuth), 200, "")
	response := <-result
	expectStatus(t, response, 200, "")
	if !strings.Contains(response.Body.String(), ciphertext) {
		t.Fatal("opaque answer was changed")
	}
	var scopes int
	if err := s.Pool.QueryRow(ctx, "SELECT count(*) FROM transport_scopes").Scan(&scopes); err != nil || scopes != 0 {
		t.Fatal("notification-only use created a VNT scope", scopes, err)
	}
	requestID, _ = security.ID()
	read := map[string]string{"request_id": requestID, "ciphertext": ciphertext}
	go func() { result <- webRequest(t, app, "POST", notice+"/read", read, mobileAuth) }()
	readRequest(requestID, "read")
	if _, err = s.SetBindingAccess(ctx, binding.ID, gateway, phone.PublicKey, false, binding.AccessRevision, false); err != nil {
		t.Fatal(err)
	}
	app.Hub.CloseBinding(gateway.AccountID, binding.ID)
	expectStatus(t, webRequest(t, app, "POST", "/v1/gateway/notifications/"+binding.ID+"/reply/"+requestID, answer, gatewayAuth), 200, "")
	expectStatus(t, <-result, 403, "")
	if _, err := stream.ReadByte(); err == nil {
		t.Fatal("revoked notification subscription remained open")
	}
}
