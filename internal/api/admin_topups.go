package api

import (
	"errors"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/mc373906408/codex-mobile-bridge-server/internal/store"
)

func (a *Server) adminTopup(w http.ResponseWriter, r *http.Request) error {
	p, err := a.administrator(r)
	if err != nil {
		return err
	}
	if !a.Config.Paid() {
		return failure{404, "topup_disabled"}
	}
	var in struct {
		Days       *int                `json:"days"`
		TargetDate *string             `json:"target_date"`
		Note       string              `json:"note"`
		RequestID  string              `json:"request_id"`
		Targets    []store.TopupTarget `json:"targets"`
	}
	if err = body(w, r, &in); err != nil {
		return err
	}
	in.Note = strings.TrimSpace(in.Note)
	if (in.Days == nil) == (in.TargetDate == nil) || len(in.Note) > 1000 || !utf8.ValidString(in.Note) || strings.ContainsRune(in.Note, '\x00') {
		return bad("invalid_topup")
	}
	var days int
	var targetDate string
	if in.Days != nil {
		days = *in.Days
		if days < 1 || days > 3650 {
			return bad("invalid_topup")
		}
	} else {
		targetDate = *in.TargetDate
		if targetDate == "" {
			return bad("invalid_topup_date")
		}
	}
	id := r.PathValue("id")
	if id != "" {
		if in.Targets != nil {
			return bad("invalid_topup")
		}
		if err = validID(id); err != nil {
			return err
		}
		if err = validID(in.RequestID); err != nil {
			return err
		}
		in.Targets = []store.TopupTarget{{AccountID: id, RequestID: in.RequestID}}
	} else if in.RequestID != "" || !store.ValidTopupTargets(in.Targets) {
		return bad("invalid_topup_targets")
	}
	results, err := a.Store.TopupMany(r.Context(), p, in.Targets, days, targetDate, in.Note)
	if errors.Is(err, store.ErrTopupDate) {
		return bad("invalid_topup_date")
	}
	if err != nil {
		return err
	}
	if id != "" {
		writeJSON(w, http.StatusOK, results[0])
	} else {
		writeJSON(w, http.StatusOK, map[string]any{"topups": results})
	}
	return nil
}
