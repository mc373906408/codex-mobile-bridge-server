package api

import (
	"context"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/coder/websocket"
	"github.com/mc373906408/codex-mobile-bridge-server/internal/store"
	"github.com/mc373906408/codex-mobile-bridge-server/internal/transport"
)

const probePolicy = "bridge-probe-backoff-v1"

func (a *Server) transportSession(w http.ResponseWriter, r *http.Request) error {
	role := r.PathValue("role")
	if role != "mobile" && role != "gateway" {
		return store.ErrDenied
	}
	d, token, err := a.device(r, role, true)
	if err != nil {
		return err
	}
	id := r.PathValue("id")
	if err = validID(id); err != nil {
		return err
	}
	var scope store.TransportScope
	var b store.Binding
	if role == "gateway" {
		scope, b, err = a.Store.GatewayTransport(r.Context(), id, d)
	} else {
		scope, b, err = a.Store.MobileTransport(r.Context(), id, d)
	}
	if err != nil {
		return err
	}
	if role == "mobile" {
		a.Hub.TransportReady(d.AccountID, b.GatewayID, scope.ID, scope.Service)
	}
	settings := transport.Settings(scope, strings.Replace(a.Config.Origin, "https://", "wss://", 1)+"/v1/transport/connect", token)
	result := map[string]any{"protocol": "vnt-v1", "origin": a.Config.Origin, "account_id": d.AccountID, "device_id": d.ID, "binding": b, "web_session_id": scope.WebSessionID, "web_origin": a.Config.WebOrigin, "settings": settings}
	if scope.Service == store.MobileTransportService && b.Status == "active" {
		result["probe_policy"] = probePolicy
	}
	writeJSON(w, 200, result)
	return nil
}

func (a *Server) transportProbe(w http.ResponseWriter, r *http.Request) error {
	role, id := r.PathValue("role"), r.PathValue("id")
	if role != "mobile" {
		return store.ErrDenied
	}
	if err := validID(id); err != nil {
		return err
	}
	device, _, err := a.device(r, role, true)
	if err != nil {
		return err
	}
	var input struct {
		Generation int64  `json:"generation"`
		Policy     string `json:"policy"`
	}
	if err = body(w, r, &input); err != nil {
		return err
	}
	if input.Policy != probePolicy {
		return bad("invalid_probe_policy")
	}
	scope, binding, err := a.Store.MobileTransport(r.Context(), id, device)
	if err != nil {
		return err
	}
	if input.Generation != scope.Generation {
		return store.ErrConflict
	}
	if binding.Status != "active" {
		return store.ErrDenied
	}
	grant, err := a.Store.ClaimTransportProbe(r.Context(), scope)
	if err != nil {
		return err
	}
	writeJSON(w, 200, grant)
	return nil
}

func (a *Server) transportConnect(w http.ResponseWriter, r *http.Request) error {
	trace := a.newTransportLog(r)
	trace.stage("received", nil)
	if r.Header.Get("Origin") != "" || r.URL.RawQuery != "" {
		return store.ErrDenied
	}
	if a.vntClient == nil {
		return failure{503, "transport_unavailable"}
	}
	role := r.Header.Get("X-Bridge-Role")
	id := r.Header.Get("X-Bridge-Scope")
	if err := validID(id); err != nil {
		return err
	}
	var d store.Device
	var scope store.TransportScope
	var token string
	var err error
	if role == "web" {
		authorization := r.Header.Get("Authorization")
		if !strings.HasPrefix(authorization, "Bearer ") || len(authorization) > 4096 {
			return failure{401, "authentication_required"}
		}
		token = strings.TrimPrefix(authorization, "Bearer ")
		scope, err = transport.AuthenticateWeb(r.Context(), a.Store, token)
	} else if role == "gateway" || role == "mobile" {
		d, token, err = a.device(r, role, true)
		if err == nil {
			if role == "gateway" {
				scope, _, err = a.Store.GatewayTransport(r.Context(), id, d)
			} else {
				scope, _, err = a.Store.MobileTransport(r.Context(), id, d)
			}
		}
	} else {
		return store.ErrDenied
	}
	if err != nil {
		trace.stage("authority_rejected", err)
		return err
	}
	if scope.ID != id {
		return store.ErrDenied
	}
	generation, err := strconv.ParseInt(r.Header.Get("X-Bridge-Generation"), 10, 64)
	if err != nil || generation != scope.Generation {
		return store.ErrDenied
	}
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	release, ok := a.Hub.ReserveTransport(scope, d, cancel)
	if !ok {
		trace.stage("capacity_rejected", nil)
		return failure{429, "capacity"}
	}
	defer release()
	if err = a.reviewTransport(ctx, scope, token); err != nil {
		trace.stage("review_rejected", err)
		return err
	}
	trace.stage("authorized", nil, "generation", generation)
	ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{CompressionMode: websocket.CompressionDisabled})
	if err != nil {
		trace.stage("upgrade_failed", err)
		return nil
	}
	defer ws.CloseNow()
	ws.SetReadLimit(65536)
	firstCtx, done := context.WithTimeout(ctx, 5*time.Second)
	kind, first, err := ws.Read(firstCtx)
	done()
	if err != nil || kind != websocket.MessageBinary || transport.ValidateRegistration(first, scope.Group, scope.Node) != nil {
		trace.stage("registration_rejected", err, "frame_bytes", len(first))
		return nil
	}
	trace.stage("registered", nil)
	dial, stopDial := context.WithTimeout(ctx, 5*time.Second)
	upstream, _, err := websocket.Dial(dial, a.Config.VNTTarget, &websocket.DialOptions{HTTPClient: a.vntClient, CompressionMode: websocket.CompressionDisabled})
	stopDial()
	if err != nil {
		trace.stage("upstream_connect_failed", err)
		return nil
	}
	defer upstream.CloseNow()
	upstream.SetReadLimit(65536)
	write, stopWrite := context.WithTimeout(ctx, 5*time.Second)
	err = upstream.Write(write, websocket.MessageBinary, first)
	stopWrite()
	if err != nil {
		trace.stage("upstream_register_failed", err)
		return nil
	}
	trace.stage("forwarding", nil)
	finished := make(chan struct{}, 3)
	go func() {
		defer func() { finished <- struct{}{} }()
		ticker := time.NewTicker(20 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
			check, stop := context.WithTimeout(ctx, 5*time.Second)
			e := a.reviewTransport(check, scope, token)
			if e == nil {
				e = ws.Ping(check)
			}
			stop()
			if e != nil {
				trace.stage("authority_or_ping_failed", e)
				return
			}
		}
	}()
	copyFrames := func(dst, src *websocket.Conn, validate bool, direction string) {
		var frames, bytes int64
		defer func() { trace.stage("stream_end", nil, "direction", direction, "frames", frames, "bytes", bytes) }()
		defer func() { finished <- struct{}{} }()
		next := time.Now()
		var probeCheck time.Time
		for {
			read, stop := context.WithTimeout(ctx, 60*time.Second)
			kind, data, e := src.Read(read)
			stop()
			if e != nil || kind != websocket.MessageBinary {
				trace.stage("read_end", e, "direction", direction)
				return
			}
			if validate {
				if transport.ValidatePacket(data, scope.Node, scope.Peer) != nil {
					trace.stage("packet_rejected", nil, "direction", direction, "frame_bytes", len(data))
					return
				}
				if reply, probe := transport.ProbeHandshake(data); probe {
					now := time.Now()
					if now.Before(probeCheck) {
						continue
					}
					probeCheck = now.Add(time.Second)
					check, stop := context.WithTimeout(ctx, time.Second)
					allowed, _ := a.Store.AdvanceTransportProbe(check, scope, reply)
					stop()
					if !allowed {
						continue
					}
				}
			}
			if a.Config.BytesPerSecond > 0 {
				now := time.Now()
				if next.Before(now) {
					next = now
				}
				next = next.Add(time.Duration(len(data)) * time.Second / time.Duration(a.Config.BytesPerSecond))
				timer := time.NewTimer(time.Until(next))
				select {
				case <-ctx.Done():
					timer.Stop()
					return
				case <-timer.C:
				}
			}
			write, stop := context.WithTimeout(ctx, 10*time.Second)
			e = dst.Write(write, kind, data)
			stop()
			if e != nil {
				trace.stage("write_end", e, "direction", direction)
				return
			}
			frames++
			bytes += int64(len(data))
		}
	}
	go copyFrames(upstream, ws, true, "client_to_vnts")
	go copyFrames(ws, upstream, false, "vnts_to_client")
	<-finished
	cancel()
	ws.CloseNow()
	upstream.CloseNow()
	<-finished
	<-finished
	trace.stage("closed", nil)
	return nil
}

func (a *Server) reviewTransport(ctx context.Context, scope store.TransportScope, token string) error {
	var latest store.TransportScope
	var err error
	if scope.Role == "web" {
		latest, err = a.Store.WebTransport(ctx, scope.GatewayID, scope.WebSessionID, scope.AccountID)
	} else {
		var current store.Device
		current, err = a.Store.Device(ctx, token, scope.Role)
		if err == nil {
			if scope.Role == "gateway" {
				latest, _, err = a.Store.GatewayTransport(ctx, scope.ID, current)
			} else {
				latest, _, err = a.Store.MobileTransport(ctx, scope.ID, current)
			}
		}
	}
	if err != nil {
		return err
	}
	if latest.ID != scope.ID || latest.Generation != scope.Generation {
		return store.ErrDenied
	}
	entitlement, err := a.Store.Entitlement(ctx, scope.AccountID, a.Config.Paid())
	if err != nil {
		return err
	}
	if !entitlement.Active {
		return failure{402, "entitlement_required"}
	}
	return ctx.Err()
}
