package store

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/mc373906408/codex-mobile-bridge-server/internal/security"
)

const MobileTransportService = "bridge.mobile.v1"
const WebTransportService = "bridge.web.v1"

type TransportScope struct {
	ID             string `json:"scope_id"`
	Generation     int64  `json:"generation"`
	Role           string `json:"role"`
	Node           string `json:"node"`
	Peer           string `json:"peer"`
	Group          string `json:"group"`
	Secret         string `json:"secret"`
	Service        string `json:"service"`
	AccountID      string `json:"-"`
	GatewayID      string `json:"-"`
	BindingID      string `json:"-"`
	WebSessionID   string `json:"-"`
	Authority      string `json:"-"`
	GatewaySession string `json:"-"`
}

// Rechecks the live binding for every admission. A persisted key is not an offline grant.
func (s *Store) MobileTransport(ctx context.Context, id string, d Device) (TransportScope, Binding, error) {
	if d.Role != "gateway" && d.Role != "mobile" {
		return TransportScope{}, Binding{}, ErrDenied
	}
	b, err := s.Binding(ctx, id, d, true)
	if err != nil {
		return TransportScope{}, b, err
	}
	var gatewaySession, mobileSession string
	err = s.Pool.QueryRow(ctx, `SELECT g.session_id,i.session_id FROM gateways g,installations i WHERE g.id=$1 AND i.id=$2`, b.GatewayID, b.InstallationID).Scan(&gatewaySession, &mobileSession)
	if err != nil {
		return TransportScope{}, b, err
	}
	scope := TransportScope{ID: b.ID, AccountID: d.AccountID, GatewayID: b.GatewayID, BindingID: b.ID, Service: MobileTransportService,
		Authority: fmt.Sprintf("%d:%s:%s", b.AccessRevision, gatewaySession, mobileSession), Role: d.Role, Node: "001", Peer: "002"}
	if d.Role == "mobile" {
		scope.Node, scope.Peer = "002", "001"
	}
	scope, err = s.ensureTransportScope(ctx, scope)
	return scope, b, err
}

func (s *Store) ensureTransportScope(ctx context.Context, scope TransportScope) (TransportScope, error) {
	err := pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		// Serialize creation/rotation across both endpoints and across server restarts.
		if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock(hashtextextended($1,88))", scope.ID); err != nil {
			return err
		}
		var current string
		var authorityError error
		if scope.BindingID != "" {
			authorityError = tx.QueryRow(ctx, `SELECT b.access_revision::text||':'||g.session_id::text||':'||i.session_id::text
                FROM bindings b JOIN gateways g ON g.id=b.gateway_id JOIN installations i ON i.id=b.installation_id
                JOIN sessions gs ON gs.id=g.session_id JOIN sessions ms ON ms.id=i.session_id
                WHERE b.id=$1 AND g.account_id=$2 AND i.account_id=$2 AND g.revoked_at IS NULL AND i.revoked_at IS NULL
                AND gs.revoked_at IS NULL AND ms.revoked_at IS NULL AND gs.refresh_expires_at>now() AND ms.refresh_expires_at>now()
                AND (b.status='active' OR b.status='pending' AND b.pair_expires_at>clock_timestamp())
                FOR SHARE OF b,g,i`, scope.BindingID, scope.AccountID).Scan(&current)
		} else {
			authorityError = tx.QueryRow(ctx, `SELECT g.session_id::text||':'||web.id::text
                FROM gateways g JOIN sessions gs ON gs.id=g.session_id JOIN sessions web ON web.account_id=g.account_id
                WHERE g.id=$1 AND web.id=$2 AND g.account_id=$3 AND g.revoked_at IS NULL
                AND gs.revoked_at IS NULL AND gs.refresh_expires_at>now() AND web.revoked_at IS NULL
                AND web.purpose='web_client' AND web.web_expires_at>now() AND web.refresh_expires_at>now()
                FOR SHARE OF g`, scope.GatewayID, scope.WebSessionID, scope.AccountID).Scan(&current)
		}
		if errors.Is(authorityError, pgx.ErrNoRows) {
			return ErrDenied
		}
		if authorityError != nil {
			return authorityError
		}
		if current != scope.Authority {
			return ErrConflict
		}
		var authority string
		var encrypted []byte
		err := tx.QueryRow(ctx, "SELECT generation,authority,group_id,encrypted_key FROM transport_scopes WHERE id=$1 FOR UPDATE", scope.ID).Scan(&scope.Generation, &authority, &scope.Group, &encrypted)
		if err != nil && err != pgx.ErrNoRows {
			return err
		}
		if err == pgx.ErrNoRows || authority != scope.Authority {
			raw, err := security.Random(16)
			if err != nil {
				return err
			}
			scope.Group = hex.EncodeToString(raw)
			key, err := security.Token()
			if err != nil {
				return err
			}
			scope.Secret = key
			scope.Generation++
			encrypted, err = s.Vault.Seal(fmt.Sprintf("vnt:%s:%d", scope.ID, scope.Generation), []byte(key))
			if err != nil {
				return err
			}
			_, err = tx.Exec(ctx, `INSERT INTO transport_scopes(id,account_id,gateway_id,binding_id,web_session_id,service,generation,authority,group_id,encrypted_key)
    VALUES($1,$2,$3,NULLIF($4,'')::uuid,NULLIF($5,'')::uuid,$6,$7,$8,$9,$10)
    ON CONFLICT(id) DO UPDATE SET generation=EXCLUDED.generation,authority=EXCLUDED.authority,group_id=EXCLUDED.group_id,encrypted_key=EXCLUDED.encrypted_key,updated_at=clock_timestamp(),probe_expires_at=NULL,probe_phase=0`,
				scope.ID, scope.AccountID, scope.GatewayID, scope.BindingID, scope.WebSessionID, scope.Service, scope.Generation, scope.Authority, scope.Group, encrypted)
			return err
		}
		key, err := s.Vault.Open(fmt.Sprintf("vnt:%s:%d", scope.ID, scope.Generation), encrypted)
		scope.Secret = string(key)
		return err
	})
	return scope, err
}

func (s *Store) WebTransport(ctx context.Context, gateway, session, account string) (TransportScope, error) {
	if _, err := s.WebClientDeadline(ctx, session, account); err != nil {
		return TransportScope{}, err
	}
	var gatewaySession string
	err := s.Pool.QueryRow(ctx, `SELECT g.session_id FROM gateways g JOIN sessions gs ON gs.id=g.session_id
 WHERE g.id=$1 AND g.account_id=$2 AND g.revoked_at IS NULL AND gs.revoked_at IS NULL AND gs.refresh_expires_at>now()`, gateway, account).Scan(&gatewaySession)
	if errors.Is(err, pgx.ErrNoRows) {
		return TransportScope{}, ErrDenied
	}
	if err != nil {
		return TransportScope{}, err
	}
	// UUID scope identity is durable. The unique session/gateway index resolves concurrent requests.
	var id string
	err = s.Pool.QueryRow(ctx, "SELECT id FROM transport_scopes WHERE gateway_id=$1 AND web_session_id=$2", gateway, session).Scan(&id)
	if err == pgx.ErrNoRows {
		// Reuse the session UUID namespace deterministically without exposing an admission token.
		digest := security.Digest("vnt-web:" + gateway + ":" + session)
		digest[6] = (digest[6] & 0x0f) | 0x80
		digest[8] = (digest[8] & 0x3f) | 0x80
		id = fmt.Sprintf("%x-%x-%x-%x-%x", digest[:4], digest[4:6], digest[6:8], digest[8:10], digest[10:16])
	} else if err != nil {
		return TransportScope{}, err
	}
	return s.ensureTransportScope(ctx, TransportScope{ID: id, AccountID: account, GatewayID: gateway, WebSessionID: session,
		Service: WebTransportService, Authority: gatewaySession + ":" + session, GatewaySession: gatewaySession, Role: "web", Node: "002", Peer: "001"})
}

func (s *Store) GatewayTransport(ctx context.Context, id string, d Device) (TransportScope, Binding, error) {
	var session string
	err := s.Pool.QueryRow(ctx, "SELECT web_session_id FROM transport_scopes WHERE id=$1 AND gateway_id=$2 AND account_id=$3 AND web_session_id IS NOT NULL", id, d.ID, d.AccountID).Scan(&session)
	if err == pgx.ErrNoRows {
		return s.MobileTransport(ctx, id, d)
	}
	if err != nil {
		return TransportScope{}, Binding{}, err
	}
	scope, err := s.WebTransport(ctx, d.ID, session, d.AccountID)
	scope.Role, scope.Node, scope.Peer = "gateway", "001", "002"
	return scope, Binding{}, err
}
