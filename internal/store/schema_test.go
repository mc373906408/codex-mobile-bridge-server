package store_test

import (
	"context"
	"strings"
	"testing"

	"github.com/mc373906408/codex-mobile-bridge-server/internal/testutil"
)

func TestCurrentSchemaRejectsRetiredDevelopmentMigrations(t *testing.T) {
	s := testutil.Database(t)
	ctx := context.Background()
	var count int
	var migrationsBefore int
	if err := s.Pool.QueryRow(ctx, "SELECT count(*) FROM schema_migrations").Scan(&migrationsBefore); err != nil {
		t.Fatal(err)
	}
	if err := s.Pool.QueryRow(ctx, `SELECT count(*) FROM information_schema.tables
		WHERE table_schema=current_schema() AND table_name IN ('pairings','email_verification_codes')`).Scan(&count); err != nil || count != 0 {
		t.Fatal("fresh schema contains retired tables", err)
	}
	if _, err := s.Pool.Exec(ctx, "INSERT INTO schema_migrations(name) VALUES('001_core.sql')"); err != nil {
		t.Fatal(err)
	}
	if err := s.Migrate(ctx); err == nil || !strings.Contains(err.Error(), "unsupported development database schema") {
		t.Fatal("old migration history must fail explicitly instead of claiming compatibility", err)
	}
	if err := s.Pool.QueryRow(ctx, "SELECT count(*) FROM schema_migrations").Scan(&count); err != nil || count != migrationsBefore+1 {
		t.Fatal("refusing an old database must not rewrite its migration history", err)
	}
}

func TestExplicitPairingMigrationKeepsApprovedBindings(t *testing.T) {
	s := testutil.Database(t)
	ctx := context.Background()
	gateway, phone, approved := testutil.Devices(t, s)
	account, err := s.AccountByLogin(ctx, "devices")
	if err != nil {
		t.Fatal(err)
	}
	otherPhone := enrollDirectoryDevice(t, s, account, "mobile", "Unapproved phone", 3)
	if _, err = s.Pool.Exec(ctx, `
		ALTER TABLE bindings DROP COLUMN pair_expires_at, DROP COLUMN replaces_binding_id;
		DROP INDEX pending_binding;
		DROP INDEX live_binding;
		CREATE UNIQUE INDEX live_binding ON bindings(gateway_id,installation_id) WHERE status <> 'revoked';
		DELETE FROM schema_migrations WHERE name='007_explicit_pairing.sql'`); err != nil {
		t.Fatal(err)
	}
	var pending string
	if err = s.Pool.QueryRow(ctx, `INSERT INTO bindings(id,gateway_id,installation_id) VALUES(gen_random_uuid(),$1,$2) RETURNING id`, gateway.ID, otherPhone.ID).Scan(&pending); err != nil {
		t.Fatal(err)
	}
	if err = s.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	if err = s.Migrate(ctx); err != nil {
		t.Fatal("applying the migration twice failed", err)
	}
	if current, err := s.Binding(ctx, approved.ID, phone, false); err != nil || current.AccessRevision != approved.AccessRevision {
		t.Fatal("existing approval changed", err)
	}
	if retired, err := s.DirectoryBinding(ctx, pending, otherPhone); err != nil || retired.Status != "revoked" {
		t.Fatal("legacy unapproved entry was not retired", err)
	}
	if items := directory(t, s, gateway); len(items) != 1 || items[0].ID != approved.ID {
		t.Fatal("legacy request still pollutes the gateway directory", items)
	}
}
