package api

import (
	"context"
	"encoding/base64"
	"errors"
	"net/http"
	"time"

	"github.com/mc373906408/codex-mobile-bridge-server/internal/relay"
	"github.com/mc373906408/codex-mobile-bridge-server/internal/store"
)

const noticeSnapshotWire = 512000 + 1024
const noticeReadWire = 4096 + 128

func (a *Server) notificationRoutes() {
	a.handle("POST /v1/notifications/{id}/snapshot", a.noticeRequest)
	a.handle("POST /v1/notifications/{id}/read", a.noticeRequest)
	a.handle("GET /v1/notifications/{id}/events", a.noticeEvents)
	a.handle("POST /v1/gateway/notifications/changed", a.noticeChanged)
	a.handle("POST /v1/gateway/notifications/{id}/reply/{request}", a.noticeReply)
}

func noticeCiphertext(value string, maxBytes int) bool {
	if len(value) > base64.StdEncoding.EncodedLen(maxBytes) {
		return false
	}
	raw, err := base64.StdEncoding.Strict().DecodeString(value)
	return err == nil && len(raw) >= 52 && len(raw) <= maxBytes
}

func (a *Server) noticeBinding(r *http.Request) (store.Device, store.Binding, error) {
	id := r.PathValue("id")
	if err := validID(id); err != nil {
		return store.Device{}, store.Binding{}, err
	}
	d, _, err := a.device(r, "mobile", true)
	if err != nil {
		return d, store.Binding{}, err
	}
	b, err := a.Store.Binding(r.Context(), id, d, false)
	return d, b, err
}

func (a *Server) noticeRequest(w http.ResponseWriter, r *http.Request) error {
	d, b, err := a.noticeBinding(r)
	if err != nil {
		return err
	}
	var input struct {
		Request    string `json:"request_id"`
		Ciphertext string `json:"ciphertext"`
	}
	if err = bodyLimit(w, r, &input, 8192); err != nil {
		return err
	}
	if err = validID(input.Request); err != nil {
		return err
	}
	operation := "snapshot"
	if r.URL.Path == "/v1/notifications/"+b.ID+"/read" {
		operation = "read"
		if !noticeCiphertext(input.Ciphertext, noticeReadWire) {
			return bad("invalid_notification_ciphertext")
		}
	} else if input.Ciphertext != "" {
		return bad("invalid_notification_ciphertext")
	}
	if err = a.limit(r, "notification-read", b.ID, 120, time.Minute); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	result, err := a.Hub.RequestNotice(ctx, d, b, input.Request, operation, input.Ciphertext)
	if errors.Is(err, relay.ErrNoticeCapacity) {
		return failure{429, "capacity"}
	}
	if err != nil {
		return failure{503, "notification_gateway_unavailable"}
	}
	latest, binding, err := a.noticeBinding(r)
	if err != nil {
		return err
	}
	if latest.ID != d.ID || latest.SessionID != d.SessionID || binding.AccessRevision != b.AccessRevision {
		return store.ErrDenied
	}
	if result.Status != http.StatusOK {
		return failure{result.Status, "notification_unavailable"}
	}
	writeJSON(w, http.StatusOK, map[string]string{"ciphertext": result.Ciphertext})
	return nil
}

func (a *Server) noticeReply(w http.ResponseWriter, r *http.Request) error {
	d, _, err := a.device(r, "gateway", true)
	if err != nil {
		return err
	}
	id, request := r.PathValue("id"), r.PathValue("request")
	if validID(id) != nil || validID(request) != nil {
		return bad("invalid_id")
	}
	if err = a.limit(r, "notification-reply", d.ID, 1024, time.Minute); err != nil {
		return err
	}
	var result relay.NoticeResult
	if err = bodyLimit(w, r, &result, 700000); err != nil {
		return err
	}
	switch result.Status {
	case http.StatusOK:
		if !noticeCiphertext(result.Ciphertext, noticeSnapshotWire) {
			return bad("invalid_notification_ciphertext")
		}
	case 403, 409, 503:
		if result.Ciphertext != "" {
			return bad("invalid_notification_ciphertext")
		}
	default:
		return bad("invalid_notification_status")
	}
	if !a.Hub.ReplyNotice(d, id, request, result) {
		return store.ErrDenied
	}
	writeJSON(w, 200, map[string]bool{"accepted": true})
	return nil
}

func (a *Server) noticeChanged(w http.ResponseWriter, r *http.Request) error {
	d, _, err := a.device(r, "gateway", true)
	if err != nil {
		return err
	}
	var input struct {
		Bindings []string `json:"binding_ids"`
	}
	if err = body(w, r, &input); err != nil {
		return err
	}
	if len(input.Bindings) == 0 || len(input.Bindings) > 200 {
		return bad("invalid_notification_bindings")
	}
	ids := make(map[string]bool, len(input.Bindings))
	for _, id := range input.Bindings {
		if err = validID(id); err != nil {
			return err
		}
		ids[id] = true
	}
	if err = a.limit(r, "notification-change", d.ID, 120, time.Minute); err != nil {
		return err
	}
	a.Hub.NoticeChanged(d, ids)
	writeJSON(w, 200, map[string]bool{"accepted": true})
	return nil
}

func (a *Server) noticeEvents(w http.ResponseWriter, r *http.Request) error {
	d, b, err := a.noticeBinding(r)
	if err != nil {
		return err
	}
	ctx, changed, release, ok := a.Hub.WatchNotice(r.Context(), d, b)
	if !ok {
		return failure{429, "capacity"}
	}
	defer release()
	r = r.WithContext(ctx)
	current := func() error {
		check, finish := context.WithTimeout(ctx, 5*time.Second)
		defer finish()
		latest, binding, err := a.noticeBinding(r.WithContext(check))
		if err == nil && (latest.ID != d.ID || latest.SessionID != d.SessionID || binding.AccessRevision != b.AccessRevision) {
			return store.ErrDenied
		}
		return err
	}
	if err = current(); err != nil {
		return err
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("X-Accel-Buffering", "no")
	ctrl := http.NewResponseController(w)
	ticker := time.NewTicker(15 * time.Second)
	defer ticker.Stop()
	for {
		message := ""
		select {
		case <-ctx.Done():
			return nil
		case <-changed:
			message = "data: changed\n\n"
		case <-ticker.C:
			message = ": heartbeat\n\n"
		}
		if current() != nil {
			return nil
		}
		_ = ctrl.SetWriteDeadline(time.Now().Add(5 * time.Second))
		if _, err = w.Write([]byte(message)); err != nil || ctrl.Flush() != nil {
			return nil
		}
		_ = ctrl.SetWriteDeadline(time.Time{})
	}
}
