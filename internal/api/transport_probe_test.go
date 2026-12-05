package api

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/mc373906408/codex-mobile-bridge-server/internal/store"
	"github.com/mc373906408/codex-mobile-bridge-server/internal/testutil"
	"github.com/mc373906408/codex-mobile-bridge-server/internal/transport"
)

func TestProbeBackoffPersistsAndOnlyAdmitsOneNegotiationPerBinding(t *testing.T) {
	s := testutil.Database(t)
	gateway, phone, binding := testutil.Devices(t, s)
	newServer := func() *Server {
		t.Helper()
		a, err := New(testutil.Config(), s)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(a.Hub.Shutdown)
		return a
	}
	app := newServer()
	route := "/v1/transport/mobile/" + binding.ID
	auth := map[string]string{"Authorization": "Bearer " + phone.Token}
	ready := webRequest(t, app, "POST", route, nil, auth)
	expectStatus(t, ready, 200, "")
	var admission struct {
		Policy   string               `json:"probe_policy"`
		Settings store.TransportScope `json:"settings"`
	}
	if err := json.Unmarshal(ready.Body.Bytes(), &admission); err != nil || admission.Policy != probePolicy {
		t.Fatal("active scope does not advertise probe backoff", err)
	}
	generation := admission.Settings.Generation
	claim := func(a *Server, gen int64, status int) store.ProbeGrant {
		t.Helper()
		res := webRequest(t, a, "POST", route+"/probe", map[string]any{"generation": gen, "policy": probePolicy}, auth)
		expectStatus(t, res, status, "")
		var result store.ProbeGrant
		if status == 200 && json.Unmarshal(res.Body.Bytes(), &result) != nil {
			t.Fatal("invalid probe grant")
		}
		return result
	}
	expectStatus(t, webRequest(t, app, "POST", "/v1/transport/gateway/"+binding.ID+"/probe", map[string]any{"generation": generation, "policy": probePolicy},
		map[string]string{"Authorization": "Bearer " + gateway.Token}), 403, "")
	expectStatus(t, webRequest(t, app, "POST", route+"/probe", map[string]any{"generation": generation}, auth), 400, "invalid_probe_policy")
	ctx := context.Background()
	phoneScope, _, err := s.MobileTransport(ctx, binding.ID, phone)
	if err != nil {
		t.Fatal(err)
	}
	gwScope, _, err := s.MobileTransport(ctx, binding.ID, gateway)
	if err != nil {
		t.Fatal(err)
	}
	advance := func(scope store.TransportScope, reply, want bool) {
		t.Helper()
		allowed, err := s.AdvanceTransportProbe(ctx, scope, reply)
		if err != nil || allowed != want {
			t.Fatalf("%s reply=%v: admitted %v, want %v (%v)", scope.Role, reply, allowed, want, err)
		}
	}
	advance(phoneScope, false, false)
	if result := claim(app, generation, 200); !result.Allowed || result.RetryAfterSeconds != 60 {
		t.Fatalf("first round: %+v", result)
	}
	advance(gwScope, true, false) // no initiation has reached VNTS
	advance(gwScope, false, false)
	advance(phoneScope, false, true)
	advance(phoneScope, false, false)
	advance(phoneScope, true, false)
	advance(gwScope, true, true)
	advance(gwScope, true, false)
	app = newServer()
	if result := claim(app, generation, 200); result.Allowed || result.RetryAfterSeconds <= 0 || result.RetryAfterSeconds > 60 {
		t.Fatalf("reconnect reset the deadline: %+v", result)
	}
	due := func() {
		t.Helper()
		// Skip the clock forward only in this test scope, by aging the persisted deadline.
		_, err := s.Pool.Exec(ctx, `UPDATE transport_scopes SET probe_next_at=clock_timestamp()-interval '1 day' WHERE id=$1`, binding.ID)
		if err != nil {
			t.Fatal(err)
		}
	}
	for _, delay := range []int{120, 240, 480, 960, 1920, 3600, 3600} {
		due()
		result := claim(app, generation, 200)
		if !result.Allowed || result.RetryAfterSeconds != delay {
			t.Fatalf("clock-aged round %+v, want %d seconds", result, delay)
		}
		var seconds float64
		if err := s.Pool.QueryRow(ctx, `SELECT EXTRACT(EPOCH FROM probe_next_at-clock_timestamp()) FROM transport_scopes WHERE id=$1`, binding.ID).Scan(&seconds); err != nil || math.Abs(seconds-float64(delay)) > 3 {
			t.Fatalf("unexpected stored deadline %.2f seconds, want %d (%v)", seconds, delay, err)
		}
	}
	if _, err := s.Pool.Exec(ctx, `UPDATE transport_scopes SET probe_expires_at=clock_timestamp()-interval '1 second' WHERE id=$1`, binding.ID); err != nil {
		t.Fatal(err)
	}
	advance(phoneScope, false, false)
	closed, err := s.SetBindingAccess(ctx, binding.ID, gateway, phone.PublicKey, false, binding.AccessRevision, false)
	if err != nil {
		t.Fatal(err)
	}
	claim(app, generation, 403)
	if _, err := s.SetBindingAccess(ctx, binding.ID, gateway, phone.PublicKey, true, closed.AccessRevision, false); err != nil {
		t.Fatal(err)
	}
	current, _ := deviceTransport(t, app, "mobile", binding.ID, phone, 200)
	claim(app, generation, 409)
	advance(phoneScope, false, false)
	if result := claim(app, current.Generation, 200); result.Allowed || result.RetryAfterSeconds < 3500 {
		t.Fatalf("reauthorizing the same binding reset its deadline: %+v", result)
	}
	currentScope, _, err := s.MobileTransport(ctx, binding.ID, phone)
	if err != nil {
		t.Fatal(err)
	}
	due()
	var wg sync.WaitGroup
	results := make(chan store.ProbeGrant, 8)
	for i := 0; i < cap(results); i++ {
		wg.Go(func() {
			grant, err := s.ClaimTransportProbe(ctx, currentScope)
			if err != nil {
				t.Error(err)
			}
			results <- grant
		})
	}
	wg.Wait()
	close(results)
	allowed := 0
	for grant := range results {
		if grant.Allowed {
			allowed++
		}
	}
	if allowed != 1 {
		t.Fatalf("%d callers received the same hourly slot", allowed)
	}
}

func TestTransportDropsUnscheduledPunchWithoutClosingBusinessTunnel(t *testing.T) {
	s := testutil.Database(t)
	_, phone, binding := testutil.Devices(t, s)
	upstream := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer ws.CloseNow()
		if _, _, err = ws.Read(r.Context()); err != nil { // registration
			return
		}
		for {
			kind, frame, err := ws.Read(r.Context())
			if err != nil || ws.Write(r.Context(), kind, frame) != nil {
				return
			}
		}
	}))
	t.Cleanup(upstream.Close)
	c := testutil.Config()
	c.Development = true
	app, err := New(c, s)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Hub.Shutdown)
	host := httptest.NewServer(app)
	t.Cleanup(host.Close)
	app.Config.Origin = host.URL
	app.Config.VNTTarget = "wss" + strings.TrimPrefix(upstream.URL, "https")
	app.vntClient = upstream.Client()
	scope, _ := deviceTransport(t, app, "mobile", binding.ID, phone, 200)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	ws, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(host.URL, "http")+"/v1/transport/connect", &websocket.DialOptions{
		HTTPHeader: http.Header{"Authorization": {"Bearer " + phone.Token}, "X-Bridge-Role": {"mobile"},
			"X-Bridge-Scope": {scope.ID}, "X-Bridge-Generation": {strconv.FormatInt(scope.Generation, 10)}},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer ws.CloseNow()
	node, _ := transport.NodeID(scope.Node)
	peer, _ := transport.NodeID(scope.Peer)
	reg := append([]byte{0x0a, byte(len(scope.Group))}, scope.Group...)
	reg = append(append(reg, 0x12, byte(len(scope.Node))), scope.Node...)
	reg = append(reg, 0x78, 3, 0x85, 1)
	reg = binary.LittleEndian.AppendUint32(reg, node)
	if err := ws.Write(ctx, websocket.MessageBinary, append([]byte{0x0a, byte(len(reg))}, reg...)); err != nil {
		t.Fatal(err)
	}
	frame := make([]byte, 17)
	binary.BigEndian.PutUint32(frame[8:12], node)
	binary.BigEndian.PutUint32(frame[12:16], peer)
	for _, kind := range []byte{9, 10, 33, 33} {
		frame[0] = 0x80 | kind
		frame[16]++
		if err := ws.Write(ctx, websocket.MessageBinary, frame); err != nil {
			t.Fatal(err)
		}
		if kind == 33 {
			_, got, err := ws.Read(ctx)
			if err != nil || !bytes.Equal(got, frame) {
				t.Fatal("an out-of-window probe reached VNTS or interrupted the application stream", err)
			}
		}
	}
}
