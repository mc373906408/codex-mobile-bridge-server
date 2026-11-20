package store

import (
	"context"
	"crypto/subtle"
	"errors"

	"github.com/jackc/pgx/v5"
)

type PairingGateway struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	PublicKey []byte `json:"control_public_key"`
	Online    bool   `json:"online"`
}

func (s *Store) PairingGateways(ctx context.Context, d Device) ([]PairingGateway, error) {
	if d.Role != "mobile" {
		return nil, ErrDenied
	}
	rows, err := s.Pool.Query(ctx, `SELECT g.id,g.name,g.control_public_key FROM gateways g
		WHERE g.account_id=$1 AND g.revoked_at IS NULL ORDER BY g.name,g.id LIMIT 100`, d.AccountID)
	if err != nil {
		return nil, err
	}
	return pgx.AppendRows(make([]PairingGateway, 0), rows, func(row pgx.CollectableRow) (PairingGateway, error) {
		var gateway PairingGateway
		err := row.Scan(&gateway.ID, &gateway.Name, &gateway.PublicKey)
		return gateway, err
	})
}

func (s *Store) StartPairing(ctx context.Context, d Device, gateway string, key []byte, replace string, paid bool) (Binding, error) {
	if d.Role != "mobile" {
		return Binding{}, ErrDenied
	}
	var binding string
	err := pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		var eligible bool
		err := tx.QueryRow(ctx, `SELECT a.verified AND NOT a.disabled AND NOT a.credentials_change_required
			AND (NOT $2 OR COALESCE(e.expires_at>clock_timestamp(),false)) FROM accounts a JOIN entitlements e ON e.account_id=a.id
			WHERE a.id=$1 FOR UPDATE OF a`, d.AccountID, paid).Scan(&eligible)
		if err != nil {
			return err
		}
		if !eligible {
			return ErrDenied
		}
		var desktopKey []byte
		err = tx.QueryRow(ctx, `SELECT g.control_public_key FROM gateways g JOIN sessions gs ON gs.id=g.session_id
			JOIN installations i ON i.account_id=g.account_id JOIN sessions ms ON ms.id=i.session_id
			WHERE g.id=$1 AND g.account_id=$2 AND i.id=$3 AND i.session_id=$4
			AND g.revoked_at IS NULL AND i.revoked_at IS NULL AND gs.revoked_at IS NULL AND ms.revoked_at IS NULL
			AND gs.refresh_expires_at>clock_timestamp() AND ms.refresh_expires_at>clock_timestamp()`, gateway, d.AccountID, d.ID, d.SessionID).Scan(&desktopKey)
		if errors.Is(err, pgx.ErrNoRows) || err == nil && subtle.ConstantTimeCompare(key, desktopKey) != 1 {
			return ErrDenied
		}
		if err != nil {
			return err
		}
		var previous string
		err = tx.QueryRow(ctx, `SELECT id FROM bindings WHERE gateway_id=$1 AND installation_id=$2 AND status IN ('active','disabled')`, gateway, d.ID).Scan(&previous)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		if previous != replace {
			return ErrConflict
		}
		if _, err = tx.Exec(ctx, `UPDATE bindings SET status='revoked',revoked_at=clock_timestamp(),access_revision=access_revision+1
			WHERE gateway_id=$1 AND installation_id=$2 AND status='pending' AND pair_expires_at<=clock_timestamp()`, gateway, d.ID); err != nil {
			return err
		}
		var pendingReplaces string
		err = tx.QueryRow(ctx, `SELECT id,COALESCE(replaces_binding_id::text,'') FROM bindings WHERE gateway_id=$1 AND installation_id=$2 AND status='pending'`, gateway, d.ID).Scan(&binding, &pendingReplaces)
		if err == nil {
			if pendingReplaces != replace {
				return ErrConflict
			}
			return nil
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		if err = tx.QueryRow(ctx, `INSERT INTO bindings(id,gateway_id,installation_id,pair_expires_at,replaces_binding_id)
			VALUES (gen_random_uuid(),$1,$2,clock_timestamp()+interval '10 minutes',NULLIF($3,'')::uuid) RETURNING id`, gateway, d.ID, replace).Scan(&binding); err != nil {
			return err
		}
		return RecordAudit(ctx, tx, deviceAudit(d, "binding.request", binding, nil, map[string]any{"status": "pending", "replaces_binding_id": replace}))
	})
	if err != nil {
		return Binding{}, err
	}
	return s.DirectoryBinding(ctx, binding, d)
}
