package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/mc373906408/codex-mobile-bridge-server/internal/store"
	"github.com/mc373906408/codex-mobile-bridge-server/internal/testutil"
)

func webGatewayDeleteFixture(t *testing.T) (*Server, store.Device, store.Device, store.Binding, store.Tokens) {
	t.Helper()
	s := testutil.Database(t)
	g, m, b := testutil.Devices(t, s)
	account, err := s.AccountByLogin(context.Background(), "devices")
	if err != nil {
		t.Fatal(err)
	}
	c := testutil.Config()
	c.WebOrigin = "https://web.example.test"
	a, err := New(c, s)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a.Hub.Shutdown)
	tokens, err := s.NewWebClientSession(context.Background(), account, c)
	if err != nil {
		t.Fatal(err)
	}
	return a, g, m, b, tokens
}

func webGatewayRequest(a *Server, method, path, csrf, token string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, a.Config.WebOrigin+path, nil)
	if csrf != "" {
		r.Header.Set("Origin", a.Config.WebOrigin)
		r.Header.Set("X-CSRF-Token", csrf)
	}
	if token != "" {
		r.AddCookie(&http.Cookie{Name: a.clientCookieName(false), Value: token})
	}
	w := httptest.NewRecorder()
	a.ServeHTTP(w, r)
	return w
}

func TestWebOfflineGatewayDeletionRevokesOnlyOwnedDeviceAndItsBindings(t *testing.T) {
	a, g, phone, binding, tokens := webGatewayDeleteFixture(t)
	ctx := context.Background()
	account, _ := a.Store.AccountByLogin(ctx, "devices")
	p, nativeTokens := testutil.Principal(t, a.Store, account)
	other, err := a.Store.Enroll(ctx, p, "gateway", "", "Keep this desktop", append([]byte{3}, make([]byte, 31)...), 8)
	if err != nil {
		t.Fatal(err)
	}
	otherBinding, err := a.Store.StartPairing(ctx, phone, other.ID, other.PublicKey, "", false)
	if err != nil {
		t.Fatal(err)
	}
	otherBinding, err = a.Store.ConfirmPairing(ctx, otherBinding.ID, other, phone.PublicKey, otherBinding.AccessRevision, false, "")
	if err != nil {
		t.Fatal(err)
	}
	foreignAccount := testutil.Account(t, a.Store, "foreign-device-owner")
	foreignPrincipal, _ := testutil.Principal(t, a.Store, foreignAccount)
	foreign, err := a.Store.Enroll(ctx, foreignPrincipal, "gateway", "", "Foreign", append([]byte{4}, make([]byte, 31)...), 8)
	if err != nil {
		t.Fatal(err)
	}
	path := "/_bridge/gateways/" + g.ID
	for _, tt := range []struct {
		name, token, csrf, path string
		status                  int
	}{
		{"anonymous", "", tokens.CSRF, path, 401},
		{"native token cannot be a web cookie", nativeTokens.Access, tokens.CSRF, path, 401},
		{"no CSRF", tokens.Web, "", path, 403},
		{"incorrect CSRF", tokens.Web, "wrong", path, 403},
		{"foreign target", tokens.Web, tokens.CSRF, "/_bridge/gateways/" + foreign.ID, 404},
		{"invalid target", tokens.Web, tokens.CSRF, "/_bridge/gateways/not-an-id", 400},
		{"encoded target", tokens.Web, tokens.CSRF, "/_bridge/gateways/%" + "34" + g.ID[1:], 400},
		{"query forbidden", tokens.Web, tokens.CSRF, path + "?confirm=true", 400},
	} {
		t.Run(tt.name, func(t *testing.T) {
			w := webGatewayRequest(a, http.MethodDelete, tt.path, tt.csrf, tt.token)
			if w.Code != tt.status {
				t.Fatalf("status=%d expected=%d body=%s", w.Code, tt.status, w.Body.String())
			}
		})
	}
	cross := httptest.NewRequest(http.MethodDelete, a.Config.WebOrigin+path, nil)
	cross.AddCookie(&http.Cookie{Name: a.clientCookieName(false), Value: tokens.Web})
	cross.Header.Set("Origin", a.Config.Origin)
	cross.Header.Set("X-CSRF-Token", tokens.CSRF)
	w := httptest.NewRecorder()
	a.ServeHTTP(w, cross)
	expectStatus(t, w, 403, "origin_required")
	body := httptest.NewRequest(http.MethodDelete, a.Config.WebOrigin+path, strings.NewReader(`{}`))
	body.AddCookie(&http.Cookie{Name: a.clientCookieName(false), Value: tokens.Web})
	body.Header.Set("Origin", a.Config.WebOrigin)
	body.Header.Set("X-CSRF-Token", tokens.CSRF)
	w = httptest.NewRecorder()
	a.ServeHTTP(w, body)
	expectStatus(t, w, 400, "body_not_allowed")
	// An expired subscription cannot prevent the owner from cleaning up devices.
	a.Config.Mode = "hosted"
	for range 2 {
		w = webGatewayRequest(a, http.MethodDelete, path, tokens.CSRF, tokens.Web)
		expectStatus(t, w, 200, "")
		var result struct {
			ID string `json:"deleted_gateway_id"`
		}
		if err = json.Unmarshal(w.Body.Bytes(), &result); err != nil || result.ID != g.ID {
			t.Fatal("wrong deletion receipt", err)
		}
	}
	list := webGatewayRequest(a, http.MethodGet, "/_bridge/gateways", "", tokens.Web)
	expectStatus(t, list, 200, "")
	if strings.Contains(list.Body.String(), g.ID) || !strings.Contains(list.Body.String(), other.ID) {
		t.Fatal("directory did not remove only the deleted device", list.Body.String())
	}
	if _, err = a.Store.Device(ctx, g.Token, "gateway"); !errors.Is(err, store.ErrDenied) {
		t.Fatal("deleted gateway token still works", err)
	}
	for _, device := range []store.Device{other, foreign, phone} {
		if _, err = a.Store.Device(ctx, device.Token, device.Role); err != nil {
			t.Fatal("another device lost authentication", err)
		}
	}
	var state string
	if err = a.Store.Pool.QueryRow(ctx, "SELECT status FROM bindings WHERE id=$1", binding.ID).Scan(&state); err != nil || state != "revoked" {
		t.Fatal("target binding retained access", state, err)
	}
	if err = a.Store.Pool.QueryRow(ctx, "SELECT status FROM bindings WHERE id=$1", otherBinding.ID).Scan(&state); err != nil || state != "active" {
		t.Fatal("other desktop binding was modified", state, err)
	}
	var count int
	if err = a.Store.Pool.QueryRow(ctx, "SELECT count(*) FROM audit_log WHERE action='device.revoke' AND target_id=$1 AND actor_id=$2", g.ID, account.ID).Scan(&count); err != nil || count != 1 {
		t.Fatal("deletion audit was missing or duplicated", count, err)
	}
}

func TestWebOfflineGatewayDeletionRejectsOnlineEvenWhenWebIsDisabled(t *testing.T) {
	for _, webEnabled := range []bool{false, true} {
		t.Run(map[bool]string{false: "web disabled", true: "web enabled"}[webEnabled], func(t *testing.T) {
			a, g, _, _, tokens := webGatewayDeleteFixture(t)
			a.Config.Development = true
			server := httptest.NewServer(a)
			a.Config.Origin = server.URL
			t.Cleanup(server.Close)
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			headers := http.Header{"Authorization": {"Bearer " + g.Token}}
			if webEnabled {
				headers.Set("X-Bridge-Web", "enabled")
			}
			conn, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(server.URL, "http")+"/v1/ws/gateway", &websocket.DialOptions{HTTPHeader: headers, Subprotocols: []string{"bridge-control-v1"}})
			if err != nil {
				t.Fatal(err)
			}
			defer conn.CloseNow()
			// Gateways receive directory events as well as protocol frames.
			go func() {
				for {
					if _, _, err := conn.Read(ctx); err != nil {
						return
					}
				}
			}()
			if err = conn.Ping(ctx); err != nil {
				t.Fatal(err)
			}
			w := webGatewayRequest(a, http.MethodDelete, "/_bridge/gateways/"+g.ID, tokens.CSRF, tokens.Web)
			expectStatus(t, w, 409, "gateway_online")
			if _, err = a.Store.Device(ctx, g.Token, "gateway"); err != nil {
				t.Fatal("online gateway was revoked", err)
			}
		})
	}
}

func TestWebOfflineGatewayDeletionRollsBackAndReleasesFenceOnAuditFailure(t *testing.T) {
	a, g, _, _, tokens := webGatewayDeleteFixture(t)
	ctx := context.Background()
	if _, err := a.Store.Pool.Exec(ctx, `CREATE FUNCTION reject_web_delete_audit() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'synthetic audit failure'; END $$;
		CREATE TRIGGER reject_web_delete_audit BEFORE INSERT ON audit_log FOR EACH ROW EXECUTE FUNCTION reject_web_delete_audit()`); err != nil {
		t.Fatal(err)
	}
	path := "/_bridge/gateways/" + g.ID
	expectStatus(t, webGatewayRequest(a, http.MethodDelete, path, tokens.CSRF, tokens.Web), 500, "unavailable")
	if _, err := a.Store.Device(ctx, g.Token, "gateway"); err != nil {
		t.Fatal("audit failure did not roll back device deletion", err)
	}
	if _, err := a.Store.Pool.Exec(ctx, "DROP TRIGGER reject_web_delete_audit ON audit_log; DROP FUNCTION reject_web_delete_audit()"); err != nil {
		t.Fatal(err)
	}
	expectStatus(t, webGatewayRequest(a, http.MethodDelete, path, tokens.CSRF, tokens.Web), 200, "")
}
