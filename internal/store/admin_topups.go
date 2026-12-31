package store

import (
	"context"
	"errors"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/mc373906408/codex-mobile-bridge-server/internal/security"
)

// Keep a batch of UUID pairs and the note within the 64 KiB admin request limit.
const MaxTopupTargets = 500

var ErrTopupDate = errors.New("invalid top-up date")

type TopupTarget struct {
	AccountID string `json:"account_id"`
	RequestID string `json:"request_id"`
}

type AdminTopup struct {
	RequestID         string     `json:"request_id"`
	AccountID         string     `json:"account_id"`
	Days              int        `json:"days,omitempty"`
	TargetDate        string     `json:"target_date,omitempty"`
	Note              string     `json:"note"`
	PreviousExpiresAt *time.Time `json:"previous_expires_at"`
	ExpiresAt         time.Time  `json:"expires_at"`
	CreatedAt         time.Time  `json:"created_at"`
	Skipped           bool       `json:"skipped,omitempty"`
}

func (s *Store) Topup(ctx context.Context, actor Principal, account, requestID string, days int, note string) (AdminTopup, error) {
	results, err := s.TopupMany(ctx, actor, []TopupTarget{{AccountID: account, RequestID: requestID}}, days, "", note)
	if err != nil {
		return AdminTopup{}, err
	}
	return results[0], nil
}

func ValidTopupTargets(targets []TopupTarget) bool {
	if len(targets) == 0 || len(targets) > MaxTopupTargets {
		return false
	}
	accounts := make(map[string]bool, len(targets))
	requests := make(map[string]bool, len(targets))
	for _, target := range targets {
		_, accountErr := security.IDBytes(target.AccountID)
		_, requestErr := security.IDBytes(target.RequestID)
		if accountErr != nil || requestErr != nil || accounts[target.AccountID] || requests[target.RequestID] {
			return false
		}
		accounts[target.AccountID] = true
		requests[target.RequestID] = true
	}
	return true
}

func (s *Store) TopupMany(ctx context.Context, actor Principal, targets []TopupTarget, days int, targetDate, note string) ([]AdminTopup, error) {
	if !ValidTopupTargets(targets) || len(note) > 1000 || !utf8.ValidString(note) || strings.ContainsRune(note, '\x00') {
		return nil, ErrDenied
	}
	var until time.Time
	if targetDate != "" {
		date, err := time.ParseInLocation(time.DateOnly, targetDate, time.FixedZone("UTC+8", 8*60*60))
		if err != nil || days != 0 {
			return nil, ErrTopupDate
		}
		until = date.Add(24*time.Hour - time.Second).UTC()
	} else if days < 1 || days > 3650 {
		return nil, ErrDenied
	}
	accounts := []string{actor.ID}
	requests := make([]string, len(targets))
	for i, target := range targets {
		accounts = append(accounts, target.AccountID)
		requests[i] = target.RequestID
	}
	var results []AdminTopup
	err := pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		// Lock all participants in the same order as single-account mutations, then recheck the session.
		if len(targets) > 1 {
			if _, err := tx.Exec(ctx, "SELECT id FROM accounts WHERE id=ANY($1::uuid[]) ORDER BY id FOR UPDATE", accounts); err != nil {
				return err
			}
		}
		if err := AuthorizeAdministration(ctx, tx, actor, targets[0].AccountID); err != nil {
			return err
		}
		rows, err := tx.Query(ctx, `SELECT request_id,account_id,COALESCE(days,0),COALESCE(to_char(target_date,'YYYY-MM-DD'),''),
			note,previous_expires_at,expires_at,created_at,previous_expires_at IS NOT DISTINCT FROM expires_at
			FROM admin_topups WHERE actor_id=$1 AND request_id=ANY($2::uuid[])
			ORDER BY array_position($2::uuid[],request_id)`, actor.ID, requests)
		if err != nil {
			return err
		}
		results, err = pgx.CollectRows(rows, pgx.RowToStructByPos[AdminTopup])
		if err != nil {
			return err
		}
		// Do not mix previously granted requests with new ones on recovery.
		if len(results) > 0 {
			if len(results) != len(targets) {
				return ErrConflict
			}
			for i, receipt := range results {
				if receipt.AccountID != targets[i].AccountID || receipt.Days != days || receipt.TargetDate != targetDate || receipt.Note != note {
					return ErrConflict
				}
			}
			return nil
		}
		var eligible int
		var now time.Time
		if err = tx.QueryRow(ctx, `SELECT count(*),clock_timestamp() FROM accounts WHERE id=ANY($1::uuid[])
			AND verified AND NOT disabled AND NOT administrator`, accounts[1:]).Scan(&eligible, &now); err != nil {
			return err
		}
		if eligible != len(targets) {
			return ErrDenied
		}
		if targetDate != "" && !until.After(now) {
			return ErrTopupDate
		}
		for _, target := range targets {
			result := AdminTopup{RequestID: target.RequestID, AccountID: target.AccountID, Days: days, TargetDate: targetDate, Note: note}
			if err := grantTopup(ctx, tx, actor, &result, now, until); err != nil {
				return err
			}
			results = append(results, result)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return results, nil
}

func grantTopup(ctx context.Context, tx pgx.Tx, actor Principal, result *AdminTopup, now, until time.Time) error {
	account, requestID, days, note := result.AccountID, result.RequestID, result.Days, result.Note
	if err := tx.QueryRow(ctx, "SELECT expires_at FROM entitlements WHERE account_id=$1 FOR UPDATE", account).Scan(&result.PreviousExpiresAt); err != nil {
		return err
	}
	previous := result.PreviousExpiresAt
	if result.TargetDate == "" {
		if previous != nil && previous.After(now) {
			now = *previous
		}
		result.ExpiresAt = now.Add(time.Duration(days) * 24 * time.Hour)
	} else if previous != nil && !previous.Before(until) {
		result.ExpiresAt = *previous
		result.Skipped = true
	} else {
		result.ExpiresAt = until
	}
	// Keep receipts even for skipped accounts. A later revocation must survive a retry.
	if err := tx.QueryRow(ctx, `INSERT INTO admin_topups(actor_id,request_id,account_id,days,target_date,note,previous_expires_at,expires_at)
		VALUES($1,$2,$3,NULLIF($4::integer,0),NULLIF($5::text,'')::date,$6,$7,$8) RETURNING expires_at,created_at`,
		actor.ID, requestID, account, days, result.TargetDate, note, previous, result.ExpiresAt).Scan(&result.ExpiresAt, &result.CreatedAt); err != nil {
		return err
	}
	if result.Skipped {
		return nil
	}
	if _, err := tx.Exec(ctx, "UPDATE entitlements SET expires_at=$2 WHERE account_id=$1", account, result.ExpiresAt); err != nil {
		return err
	}
	after := map[string]any{"expires_at": result.ExpiresAt, "note": note, "request_id": requestID}
	if result.TargetDate != "" {
		after["target_date"] = result.TargetDate
	} else {
		after["days"] = days
	}
	return RecordAudit(ctx, tx, AuditEvent{ActorID: actor.ID, AccountID: account, SessionID: actor.SessionID,
		Action: "entitlement.topup", TargetID: account, Before: map[string]any{"expires_at": previous}, After: after})
}
