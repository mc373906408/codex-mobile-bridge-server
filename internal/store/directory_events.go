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
