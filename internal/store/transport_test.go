package store_test

import (
	"context"
	"github.com/mc373906408/codex-mobile-bridge-server/internal/store"
	"github.com/mc373906408/codex-mobile-bridge-server/internal/testutil"
	"sync"
	"testing"
)

func TestTransportScopesPersistEncryptIsolateAndFenceOldGenerations(t *testing.T) {
	s := testutil.Database(t)
	g, m, b := testutil.Devices(t, s)
	ctx := context.Background()
	first, _, err := s.MobileTransport(ctx, b.ID, g)
	if err != nil {
		t.Fatal(err)
	}
	second, _, err := s.MobileTransport(ctx, b.ID, m)
	if err != nil {
		t.Fatal(err)
	}
	if first.Group != second.Group || first.Secret != second.Secret || first.Generation != second.Generation || first.Node == second.Node {
		t.Fatal("scope endpoints disagree")
	}
	var encrypted []byte
	if err = s.Pool.QueryRow(ctx, "SELECT encrypted_key FROM transport_scopes WHERE id=$1", b.ID).Scan(&encrypted); err != nil {
		t.Fatal(err)
	}
	if string(encrypted) == first.Secret {
		t.Fatal("key stored without encryption")
	}
	reopened := &store.Store{Pool: s.Pool, Vault: s.Vault}
	restored, _, err := reopened.MobileTransport(ctx, b.ID, g)
	if err != nil || restored.Secret != first.Secret || restored.Generation != first.Generation {
		t.Fatal("scope did not survive service recreation", err)
	}
	wrong := g
	wrong.ID = m.ID
	if _, _, err = s.MobileTransport(ctx, b.ID, wrong); err == nil {
		t.Fatal("forged node was admitted")
	}
	other := testutil.Account(t, s, "other")
	wrong = g
	wrong.AccountID = other.ID
	if _, _, err = s.MobileTransport(ctx, b.ID, wrong); err == nil {
		t.Fatal("cross-account scope was admitted")
	}
	if _, err = s.SetBindingAccess(ctx, b.ID, g, m.PublicKey, false, b.AccessRevision, false); err != nil {
		t.Fatal(err)
	}
	if _, _, err = s.MobileTransport(ctx, b.ID, g); err == nil {
		t.Fatal("disabled scope admitted")
	}
	b, err = s.DirectoryBinding(ctx, b.ID, g)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.SetBindingAccess(ctx, b.ID, g, m.PublicKey, true, b.AccessRevision, false); err != nil {
		t.Fatal(err)
	}
	var wait sync.WaitGroup
	results := make(chan store.TransportScope, 8)
	for i := 0; i < 8; i++ {
		wait.Add(1)
		go func() {
			defer wait.Done()
			scope, _, err := s.MobileTransport(ctx, b.ID, m)
			if err != nil {
				t.Error(err)
				return
			}
			results <- scope
		}()
	}
	wait.Wait()
	close(results)
	for scope := range results {
		if scope.Generation != first.Generation+1 || scope.Group == first.Group || scope.Secret == first.Secret {
			t.Fatal("rotation or concurrent generation fence failed")
		}
	}
	var unsupported int
	if err = s.Pool.QueryRow(ctx, "SELECT count(*) FROM schema_migrations WHERE name LIKE '008_%'").Scan(&unsupported); err != nil || unsupported != 0 {
		t.Fatal("additive schema blocks old binary startup", err)
	}
}
