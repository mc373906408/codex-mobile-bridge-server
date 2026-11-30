package store

import (
	"context"
	"time"
)

func (s *Store) DirectoryDeadline(ctx context.Context, d Device) (time.Duration, error) {
	var seconds float64
	err := s.Pool.QueryRow(ctx, `SELECT COALESCE(EXTRACT(EPOCH FROM min(deadline)-clock_timestamp()),0) FROM (
        SELECT pair_expires_at AS deadline FROM bindings WHERE installation_id=$1 AND status='pending'
        UNION ALL
        SELECT gs.refresh_expires_at FROM bindings b JOIN gateways g ON g.id=b.gateway_id
        JOIN sessions gs ON gs.id=g.session_id WHERE b.installation_id=$1 AND b.status<>'revoked'
        AND g.revoked_at IS NULL AND gs.revoked_at IS NULL
        ) deadlines WHERE deadline>clock_timestamp()`, d.ID).Scan(&seconds)
	return time.Duration(seconds * float64(time.Second)), err
}

func (s *Store) GatewayDirectoryDeadline(ctx context.Context, d Device, previous *time.Time) (time.Time, time.Duration, bool, error) {
	var now time.Time
	var seconds float64
	var expired bool
	err := s.Pool.QueryRow(ctx, `WITH stamp AS (SELECT clock_timestamp() AS now), deadlines AS (
		SELECT unnest(ARRAY[
			CASE WHEN b.status='pending' THEN b.pair_expires_at END,
			CASE WHEN ms.revoked_at IS NULL THEN ms.refresh_expires_at END,
			CASE WHEN ms.revoked_at IS NULL AND ms.refresh_expires_at>stamp.now AND i.revoked_at IS NULL
				THEN i.last_seen_at+interval '60 seconds' END
		]) AS deadline
		FROM bindings b JOIN installations i ON i.id=b.installation_id
		JOIN sessions ms ON ms.id=i.session_id CROSS JOIN stamp
		WHERE b.gateway_id=$1 AND i.account_id=$2 AND b.status<>'revoked'
	) SELECT stamp.now, COALESCE(EXTRACT(EPOCH FROM min(deadline) FILTER (WHERE deadline>stamp.now)-stamp.now),0),
		COALESCE(bool_or(deadline>$3 AND deadline<=stamp.now),false)
	FROM stamp LEFT JOIN deadlines ON true GROUP BY stamp.now`, d.ID, d.AccountID, previous).Scan(&now, &seconds, &expired)
	return now, time.Duration(seconds * float64(time.Second)), expired, err
}
