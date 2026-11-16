package config

import "testing"

func TestAdministratorOriginAndSharedCloudOrigin(t *testing.T) {
	base := Config{Mode: "selfhost", Origin: "https://bridge.example.test", Listen: "127.0.0.1:8080", DataKey: make([]byte, 32), DatabaseURL: "synthetic"}
	for _, tc := range []struct{ admin, web string }{
		{"", ""},
		{"", "https://bridge.example.test:18787"},
		{"https://admin.example.test", ""},
		{"https://admin.example.test", base.Origin},
		{"https://admin.example.test", "https://web.example.test"},
	} {
		c := base
		c.AdminOrigin, c.WebOrigin = tc.admin, tc.web
		if err := c.Validate(); err != nil {
			t.Fatalf("admin %q / web %q: %v", tc.admin, tc.web, err)
		}
	}
	for _, tc := range []struct{ admin, web string }{
		{base.Origin, ""},
		{"http://admin.example.test", ""},
		{"https://Admin.example.test", ""},
		{"https://admin.example.test:443", ""},
		{"https://admin.example.test/", ""},
		{"https://admin.example.test?token=no", ""},
		{"https://user@admin.example.test", ""},
		{"https://admin.example.test", "https://admin.example.test"},
		{"", base.Origin},
		{"https://admin.example.test", "http://bridge.example.test"},
	} {
		c := base
		c.AdminOrigin, c.WebOrigin = tc.admin, tc.web
		if c.Validate() == nil {
			t.Fatalf("accepted admin %q / web %q", tc.admin, tc.web)
		}
	}
	if base.AdministratorOrigin() != base.Origin || base.AdministratorURL() != "/admin" {
		t.Fatal("legacy management origin changed")
	}
	base.AdminOrigin = "https://admin.example.test"
	if base.AdministratorOrigin() != base.AdminOrigin || base.AdministratorURL() != base.AdminOrigin+"/admin" {
		t.Fatal("dedicated management origin not advertised")
	}
}
