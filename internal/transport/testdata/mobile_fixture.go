// Run with go run on an isolated PostgreSQL instance and a local pinned VNTS.
package main

import (
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"encoding/json"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"strings"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/mc373906408/codex-mobile-bridge-server/internal/api"
	"github.com/mc373906408/codex-mobile-bridge-server/internal/security"
	"github.com/mc373906408/codex-mobile-bridge-server/internal/store"
	"github.com/mc373906408/codex-mobile-bridge-server/internal/testutil"
)

func must(err error) {
	if err != nil {
		panic(err)
	}
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	u, err := url.Parse(os.Getenv("BRIDGE_TEST_DATABASE_URL"))
	must(err)
	if u.Hostname() != "127.0.0.1" {
		log.Fatal("isolated loopback PostgreSQL required")
	}
	admin, err := pgxpool.New(ctx, u.String())
	must(err)
	defer admin.Close()
	id, err := security.ID()
	must(err)
	schema := pgx.Identifier{"bridge_mobile_fixture_" + strings.ReplaceAll(id, "-", "")}.Sanitize()
	_, err = admin.Exec(ctx, "CREATE SCHEMA "+schema)
	must(err)
	defer admin.Exec(context.Background(), "DROP SCHEMA "+schema+" CASCADE")
	q := u.Query()
	q.Set("search_path", schema)
	u.RawQuery = q.Encode()
	s, err := store.Open(ctx, u.String(), make([]byte, 32))
	must(err)
	defer s.Pool.Close()
	must(s.Migrate(ctx))
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	must(err)
	defer listener.Close()
	config := testutil.Config()
	config.Origin = "https://" + listener.Addr().String()
	config.VNTTarget = os.Getenv("BRIDGE_VNT_FIXTURE_TARGET")
	config.VNTCertificate = os.Getenv("BRIDGE_VNT_FIXTURE_UPSTREAM_CA")
	cert, key := os.Getenv("BRIDGE_VNT_FIXTURE_CERT"), os.Getenv("BRIDGE_VNT_FIXTURE_KEY")
	ca := os.Getenv("BRIDGE_VNT_FIXTURE_CA")
	if config.VNTTarget == "" || config.VNTCertificate == "" || cert == "" || key == "" || ca == "" {
		log.Fatal("fixture TLS and VNTS configuration required")
	}
	hash, err := security.Password("synthetic-relogin-password-123")
	must(err)
	a, err := s.CreateAccount(ctx, "relogin-user", hash, "")
	must(err)
	tokens, err := s.NewSession(ctx, a, config, false)
	must(err)
	p, err := s.Authenticate(ctx, tokens.Access, false)
	must(err)
	private, err := ecdh.X25519().GenerateKey(rand.Reader)
	must(err)
	gateway, err := s.Enroll(ctx, p, "gateway", "", "Synthetic Desktop", private.PublicKey().Bytes(), 8)
	must(err)
	app, err := api.New(config, s)
	must(err)
	defer app.Hub.Shutdown()
	var offline atomic.Bool
	server := &http.Server{ReadHeaderTimeout: 10 * time.Second, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == "POST" && r.URL.Path == "/.test/network":
			var in struct{ Offline bool }
			if json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&in) != nil {
				w.WriteHeader(400)
				return
			}
			offline.Store(in.Offline)
			if in.Offline {
				app.Hub.Shutdown()
			}
			w.WriteHeader(204)
		case r.Method == "POST" && r.URL.Path == "/.test/revoke":
			var in struct{ Binding string }
			if json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&in) != nil {
				w.WriteHeader(400)
				return
			}
			if err := s.RevokeBinding(r.Context(), in.Binding, a.ID); err != nil {
				w.WriteHeader(403)
				return
			}
			app.Hub.CloseBinding(a.ID, in.Binding)
			app.Hub.DirectoryChanged(a.ID)
			w.WriteHeader(204)
		case offline.Load():
			http.Error(w, "fixture cloud unavailable", http.StatusServiceUnavailable)
		default:
			app.ServeHTTP(w, r)
		}
	})}
	defer server.Close()
	go func() {
		<-ctx.Done()
		server.Close()
	}()
	settings, err := json.Marshal(map[string]any{"origin": config.Origin, "certificate": cert, "ca": ca,
		"account_id": a.ID, "gateway": gateway, "control_private": private.Bytes()})
	must(err)
	must(os.WriteFile(os.Args[1], settings, 0600))
	if err = server.ServeTLS(listener, cert, key); err != http.ErrServerClosed {
		must(err)
	}
}
