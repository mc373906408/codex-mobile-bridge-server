package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/mc373906408/codex-mobile-bridge-server/internal/testutil"
)

func TestDirectorySubscriptionInitialChangeIsolationAndRevocation(t *testing.T) {
	s := testutil.Database(t)
	c := testutil.Config()
	c.Development = true
	a, err := New(c, s)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Hub.Shutdown()
	server := httptest.NewServer(a)
	defer server.Close()
	a.Config.Origin = server.URL
	account := testutil.Account(t, s, "directory-events")
	p, _ := testutil.Principal(t, s, account)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	d, err := s.Enroll(ctx, p, "mobile", "", "Phone", append([]byte{2}, make([]byte, 31)...), 16)
	if err != nil {
		t.Fatal(err)
	}
	conn, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(server.URL, "http")+"/v1/ws/directory",
		&websocket.DialOptions{HTTPHeader: http.Header{"Authorization": {"Bearer " + d.Token}}, Subprotocols: []string{"bridge-directory-v1"}})
	if err != nil {
		t.Fatal(err)
	}
	defer conn.CloseNow()
	events := make(chan string, 10)
	go func() {
		defer close(events)
		for {
			_, data, err := conn.Read(ctx)
			if err != nil {
				return
			}
			events <- string(data)
		}
	}()
	read := func() {
		t.Helper()
		select {
		case value := <-events:
			if value != `{"kind":"changed"}` {
				t.Fatal("unexpected event", value)
			}
		case <-ctx.Done():
			t.Fatal("missing invalidation")
		}
	}
	read()
	a.Hub.DirectoryChanged("another-account")
	select {
	case <-events:
		t.Fatal("idle or other-account event leaked")
	case <-time.After(80 * time.Millisecond):
	}
	a.Hub.DirectoryChanged(account.ID)
	read()
	gp, _ := testutil.Principal(t, s, account)
	g, err := s.Enroll(ctx, gp, "gateway", "", "Desktop", append([]byte{1}, make([]byte, 31)...), 8)
	if err != nil {
		t.Fatal(err)
	}
	pending, err := s.StartPairing(ctx, d, g.ID, g.PublicKey, "", false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Pool.Exec(ctx, "UPDATE bindings SET pair_expires_at=clock_timestamp()+interval '1 second' WHERE id=$1", pending.ID); err != nil {
		t.Fatal(err)
	}
	a.Hub.DirectoryChanged(account.ID)
	read()
	read() // The pending request expires without another write or directory poll.
	bindings, err := s.DeviceBindings(ctx, d)
	if err != nil || len(bindings) != 0 {
		t.Fatal("pairing expiry did not update authoritative state", bindings, err)
	}
	pending, err = s.StartPairing(ctx, d, g.ID, g.PublicKey, "", false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.ConfirmPairing(ctx, pending.ID, g, d.PublicKey, 0, false, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Pool.Exec(ctx, "UPDATE sessions SET refresh_expires_at=clock_timestamp()+interval '1 second' WHERE id=$1", g.SessionID); err != nil {
		t.Fatal(err)
	}
	a.Hub.DirectoryChanged(account.ID)
	read()
	read() // Gateway credentials expiring also invalidate the phone directory.
	bindings, err = s.DeviceBindings(ctx, d)
	if err != nil || len(bindings) != 1 || bindings[0].SessionsValid {
		t.Fatal("gateway session expiry did not invalidate directory", bindings, err)
	}
	if err := s.RevokeResource(ctx, p, account.ID, "mobile", d.ID); err != nil {
		t.Fatal(err)
	}
	a.Hub.CloseDevice(d.ID)
	select {
	case _, open := <-events:
		if open {
			t.Fatal("revoked stream remained open")
		}
	case <-ctx.Done():
		t.Fatal("revocation did not cancel")
	}
}
