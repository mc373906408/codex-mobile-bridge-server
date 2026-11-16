package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/mc373906408/codex-mobile-bridge-server/internal/testutil"
)

func originRequest(t *testing.T, a *Server, method, origin, path, input, csrfOrigin, csrf string, cookies ...*http.Cookie) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest(method, origin+path, strings.NewReader(input))
	if input != "" {
		r.Header.Set("Content-Type", "application/json")
	}
	if csrfOrigin != "" {
		r.Header.Set("Origin", csrfOrigin)
		r.Header.Set("X-CSRF-Token", csrf)
	}
	for _, cookie := range cookies {
		r.AddCookie(cookie)
	}
	w := httptest.NewRecorder()
	a.ServeHTTP(w, r)
	return w
}

func TestDedicatedOriginsDispatchWithoutRewritingHost(t *testing.T) {
	c := testutil.Config()
	c.Origin, c.AdminOrigin = "https://bridge.example.test", "https://admin.example.test"
	c.WebOrigin = c.Origin
	a, err := New(c, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a.Hub.Shutdown)
	for _, tc := range []struct {
		origin, path string
		status       int
	}{
		{c.Origin, "/", 200},
		{c.Origin, "/_bridge/style.css", 200},
		{c.Origin, "/v1/capabilities", 200},
		{c.Origin, "/reset", 200},
		{c.Origin, "/assets/app.js", 200},
		{c.Origin, "/admin", 404},
		{c.Origin, "/v1/admin/status", 404},
		{c.AdminOrigin, "/", 303},
		{c.AdminOrigin, "/admin", 200},
		{c.AdminOrigin, "/assets/app.js", 200},
		{c.AdminOrigin, "/v1/admin/status", 401},
		{c.AdminOrigin, "/_bridge/session", 404},
		{c.AdminOrigin, "/v1/auth/login", 404},
		{"https://www.example.test", "/", 400},
		{"https://Admin.example.test", "/admin", 400},
		{"https://admin.example.test:443", "/admin", 400},
	} {
		t.Run(tc.origin+tc.path, func(t *testing.T) {
			w := originRequest(t, a, "GET", tc.origin, tc.path, "", "", "")
			expectStatus(t, w, tc.status, "")
		})
	}
	cloud := originRequest(t, a, "GET", c.Origin, "/", "", "", "")
	if !strings.Contains(cloud.Body.String(), "/_bridge/app.js") || strings.Contains(cloud.Body.String(), "/assets/app.js") {
		t.Fatal("cloud root must serve the ordinary-user website")
	}
	root := originRequest(t, a, "GET", c.AdminOrigin, "/", "", "", "")
	if root.Header().Get("Location") != "/admin" {
		t.Fatal("management root must stay on its own origin")
	}
	guest := responseCookie(t, originRequest(t, a, "GET", c.AdminOrigin, "/admin", "", "", ""), "__Host-bridge_guest")
	for _, origin := range []string{c.Origin, "https://www.example.test", "https://other.example.test"} {
		w := originRequest(t, a, "POST", c.AdminOrigin, "/web/login", "{}", origin, guest.Value, guest)
		expectStatus(t, w, 403, "csrf_required")
	}
	expectStatus(t, originRequest(t, a, "POST", c.Origin, "/web/login", "{}", c.Origin, guest.Value, guest), 404, "")
	foreignCookie := &http.Cookie{Name: a.cookieName(), Value: strings.Repeat("a", 43)}
	expectStatus(t, originRequest(t, a, "GET", c.Origin, "/v1/account", "", "", "", foreignCookie), 401, "authentication_required")
}

func TestDedicatedAdministratorLoginAndSharedCloudSessionIsolation(t *testing.T) {
	s := testutil.Database(t)
	ctx := context.Background()
	if err := s.Bootstrap(ctx, "operator", "test-only-password-123"); err != nil {
		t.Fatal(err)
	}
	ordinary := testutil.Account(t, s, "ordinary-user")
	c := testutil.Config()
	c.Origin, c.AdminOrigin = "https://bridge.example.test", "https://admin.example.test"
	c.WebOrigin = c.Origin
	a, err := New(c, s)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a.Hub.Shutdown)
	guest := responseCookie(t, originRequest(t, a, "GET", c.AdminOrigin, "/admin", "", "", ""), "__Host-bridge_guest")
	login := originRequest(t, a, "POST", c.AdminOrigin, "/web/login", `{"login":"operator","password":"test-only-password-123"}`, c.AdminOrigin, guest.Value, guest)
	expectStatus(t, login, 200, "")
	setupCookie := responseCookie(t, login, a.setupCookieName())
	setup, err := s.AdministratorSetup(ctx, setupCookie.Value)
	if err != nil {
		t.Fatal(err)
	}
	expectStatus(t, originRequest(t, a, "GET", c.AdminOrigin, "/admin/setup", "", "", "", setupCookie), 200, "")
	change := `{"login":"operator-new","password":"changed-test-password-123"}`
	expectStatus(t, originRequest(t, a, "POST", c.AdminOrigin, "/v1/admin/auth/setup", change, c.Origin, setup.CSRF, setupCookie), 403, "csrf_required")
	expectStatus(t, originRequest(t, a, "POST", c.Origin, "/v1/admin/auth/setup", change, c.Origin, setup.CSRF, setupCookie), 404, "")
	expectStatus(t, originRequest(t, a, "POST", c.AdminOrigin, "/v1/admin/auth/setup", change, c.AdminOrigin, setup.CSRF, setupCookie), 200, "")
	guest = responseCookie(t, originRequest(t, a, "GET", c.AdminOrigin, "/admin", "", "", ""), "__Host-bridge_guest")
	login = originRequest(t, a, "POST", c.AdminOrigin, "/web/login", `{"login":"operator-new","password":"changed-test-password-123"}`, c.AdminOrigin, guest.Value, guest)
	expectStatus(t, login, 200, "")
	adminCookie := responseCookie(t, login, a.cookieName())
	page := originRequest(t, a, "GET", c.AdminOrigin, "/admin", "", "", "", adminCookie)
	expectStatus(t, page, 200, "")
	principal, err := s.Authenticate(ctx, adminCookie.Value, true)
	if err != nil {
		t.Fatal(err)
	}
	expectStatus(t, originRequest(t, a, "GET", c.AdminOrigin, "/v1/account", "", "", "", adminCookie), 200, "")
	expectStatus(t, originRequest(t, a, "GET", c.AdminOrigin, "/v1/admin/status", "", "", "", adminCookie), 200, "")
	expectStatus(t, originRequest(t, a, "GET", c.Origin, "/v1/account", "", "", "", adminCookie), 401, "authentication_required")
	for _, origin := range []string{c.Origin, "https://www.example.test"} {
		expectStatus(t, originRequest(t, a, "POST", c.AdminOrigin, "/v1/auth/logout", "{}", origin, principal.CSRF, adminCookie), 403, "csrf_required")
	}
	userLogin := originRequest(t, a, "POST", c.AdminOrigin, "/web/login", `{"login":"ordinary-user","password":"test-only-password-123"}`, c.AdminOrigin, guest.Value, guest)
	expectStatus(t, userLogin, 403, "administrator_web_only")
	_, nativeTokens := testutil.Principal(t, s, ordinary)
	r := httptest.NewRequest("GET", c.AdminOrigin+"/v1/account", nil)
	r.Header.Set("Authorization", "Bearer "+nativeTokens.Access)
	w := httptest.NewRecorder()
	a.ServeHTTP(w, r)
	expectStatus(t, w, 403, "access_denied")
	r = httptest.NewRequest("GET", c.Origin+"/v1/account", nil)
	r.Header.Set("Authorization", "Bearer "+nativeTokens.Access)
	w = httptest.NewRecorder()
	a.ServeHTTP(w, r)
	expectStatus(t, w, 200, "")

	session := originRequest(t, a, "GET", c.Origin, "/_bridge/session", "", "", "")
	expectStatus(t, session, 200, "")
	webGuest := responseCookie(t, session, a.clientCookieName(true))
	webLogin := originRequest(t, a, "POST", c.Origin, "/_bridge/login", `{"login":"ordinary-user","password":"test-only-password-123"}`, c.Origin, webGuest.Value, webGuest)
	expectStatus(t, webLogin, 200, "")
	webCookie := responseCookie(t, webLogin, a.clientCookieName(false))
	expectStatus(t, originRequest(t, a, "GET", c.Origin, "/_bridge/gateways", "", "", "", webCookie), 200, "")
	expectStatus(t, originRequest(t, a, "GET", c.Origin, "/v1/account", "", "", "", webCookie), 401, "authentication_required")
	expectStatus(t, originRequest(t, a, "GET", c.AdminOrigin, "/v1/admin/status", "", "", "", webCookie), 401, "authentication_required")
	expectStatus(t, originRequest(t, a, "POST", c.AdminOrigin, "/v1/auth/logout", "{}", c.AdminOrigin, principal.CSRF, adminCookie), 200, "")
	expectStatus(t, originRequest(t, a, "GET", c.AdminOrigin, "/v1/admin/status", "", "", "", adminCookie), 401, "authentication_required")
}
