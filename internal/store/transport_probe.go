package store

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
)

const probeScope = `ts.id=$1 AND ts.generation=$2 AND ts.authority=$3 AND ts.service='bridge.mobile.v1'
	AND EXISTS (SELECT 1 FROM bindings b JOIN gateways g ON g.id=b.gateway_id
	JOIN installations i ON i.id=b.installation_id WHERE b.id=ts.binding_id AND b.status='active'
	AND g.revoked_at IS NULL AND i.revoked_at IS NULL
	AND ts.authority=b.access_revision::text||':'||g.session_id::text||':'||i.session_id::text)`

type ProbeGrant struct {
	Allowed           bool `json:"allowed"`
	RetryAfterSeconds int  `json:"retry_after_seconds"`
}

// Reserve one shared round using the database clock. A lost response or a
// disconnected peer still spends the round; there is no catch-up burst.
func (s *Store) ClaimTransportProbe(ctx context.Context, scope TransportScope) (ProbeGrant, error) {
	var grant ProbeGrant
	if scope.Service != MobileTransportService || scope.Role != "mobile" {
		return grant, ErrDenied
	}
	err := pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		var level int
		err := tx.QueryRow(ctx, `SELECT probe_level,
			COALESCE(GREATEST(ceil(EXTRACT(EPOCH FROM probe_next_at-clock_timestamp())),0),0)::int
			FROM transport_scopes ts WHERE `+probeScope+` FOR UPDATE OF ts`,
			scope.ID, scope.Generation, scope.Authority).Scan(&level, &grant.RetryAfterSeconds)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrDenied
		}
		if err != nil || grant.RetryAfterSeconds > 0 {
			return err
		}
		grant.RetryAfterSeconds = min(60<<level, 3600)
		tag, err := tx.Exec(ctx, `UPDATE transport_scopes ts SET probe_level=LEAST(probe_level+1,6),
			probe_next_at=clock_timestamp()+make_interval(secs=>$4),
			probe_expires_at=clock_timestamp()+interval '20 seconds',probe_phase=0
			WHERE `+probeScope, scope.ID, scope.Generation, scope.Authority, float64(grant.RetryAfterSeconds))
		if err == nil && tag.RowsAffected() != 1 {
			return ErrDenied
		}
		grant.Allowed = err == nil
		return err
	})
	return grant, err
}

// The authenticated tunnel admits the phone's initiation and the desktop's
// answer once each. Rejecting a probe frame never ends the business tunnel.
func (s *Store) AdvanceTransportProbe(ctx context.Context, scope TransportScope, reply bool) (bool, error) {
	if scope.Service != MobileTransportService || !reply && scope.Role != "mobile" || reply && scope.Role != "gateway" {
		return false, nil
	}
	var phase int16
	if reply {
		phase = 1
	}
	tag, err := s.Pool.Exec(ctx, `UPDATE transport_scopes ts SET probe_phase=probe_phase+1
		WHERE `+probeScope+` AND probe_expires_at>clock_timestamp() AND probe_phase=$4`,
		scope.ID, scope.Generation, scope.Authority, phase)
	return tag.RowsAffected() == 1, err
}
