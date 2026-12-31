package api

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/mc373906408/codex-mobile-bridge-server/internal/security"
	"github.com/mc373906408/codex-mobile-bridge-server/internal/store"
	"github.com/mc373906408/codex-mobile-bridge-server/internal/testutil"
)

func TestAdminTopupExpiryIdempotencyAndConcurrency(t *testing.T) {
	s := testutil.Database(t)
	ctx := context.Background()
	a, admin, tokens, cookie := managementFixture(t, s)
	a.Config.Mode = "hosted"
	user := testutil.Account(t, s, "topup@example.test")
	path := "/v1/admin/users/" + user.ID + "/topups"
	for _, state := range []string{"inactive", "expired", "active"} {
		var original *time.Time
		if state != "inactive" {
			value := time.Now().UTC().Truncate(time.Microsecond).Add(-48 * time.Hour)
			if state == "active" {
				value = value.Add(30 * 24 * time.Hour)
			}
			original = &value
		}
		if _, err := s.Pool.Exec(ctx, "UPDATE entitlements SET expires_at=$2 WHERE account_id=$1", user.ID, original); err != nil {
			t.Fatal(err)
		}
		id, _ := security.ID()
		input := map[string]any{"days": 30, "note": "manual order", "request_id": id}
		before := time.Now().UTC()
		response := webRequest(t, a, "POST", path, input, csrfHeaders(a, tokens.CSRF), cookie)
		expectStatus(t, response, 200, "")
		var result store.AdminTopup
		if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		if state == "active" {
			if !result.ExpiresAt.Equal(original.Add(30 * 24 * time.Hour)) {
				t.Fatal("active entitlement was not extended", result)
			}
		} else if result.ExpiresAt.Before(before.Add(30*24*time.Hour)) || result.ExpiresAt.After(time.Now().UTC().Add(30*24*time.Hour)) {
			t.Fatal("server clock not used", result)
		}
		retry := webRequest(t, a, "POST", path, input, csrfHeaders(a, tokens.CSRF), cookie)
		expectStatus(t, retry, 200, "")
		if retry.Body.String() != response.Body.String() {
			t.Fatal("retry changed receipt")
		}
		input["days"] = 31
		expectStatus(t, webRequest(t, a, "POST", path, input, csrfHeaders(a, tokens.CSRF), cookie), 409, "state_conflict")
	}
	other := testutil.Account(t, s, "other-topup@example.test")
	sharedID, _ := security.ID()
	if _, err := s.Topup(ctx, admin, user.ID, sharedID, 1, "scoped"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Topup(ctx, admin, other.ID, sharedID, 1, "scoped"); err != store.ErrConflict {
		t.Fatal("request ID crossed accounts", err)
	}
	grant, err := s.Entitlement(ctx, user.ID, true)
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	results := make(chan error, 6)
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			id, _ := security.ID()
			_, err := s.Topup(ctx, admin, user.ID, id, 1, "concurrent")
			results <- err
		}()
	}
	wg.Wait()
	close(results)
	for err := range results {
		if err != nil {
			t.Fatal(err)
		}
	}
	after, err := s.Entitlement(ctx, user.ID, true)
	if err != nil || !after.ExpiresAt.Equal(grant.ExpiresAt.Add(6*24*time.Hour)) {
		t.Fatal("concurrent grants lost days", err)
	}
	var audits int
	if err = s.Pool.QueryRow(ctx, `SELECT count(*) FROM audit_log WHERE account_id=$1 AND action='entitlement.topup' AND session_id=$2`, user.ID, admin.SessionID).Scan(&audits); err != nil || audits != 10 {
		t.Fatal("exactly one audit per grant required", audits, err)
	}
	if _, err = s.Pool.Exec(ctx, "DELETE FROM accounts WHERE id=$1", user.ID); err != nil {
		t.Fatal("top-up receipts must not block account deletion", err)
	}
	if err = s.Pool.QueryRow(ctx, "SELECT count(*) FROM admin_topups WHERE account_id=$1", user.ID).Scan(&audits); err != nil || audits != 0 {
		t.Fatal("account deletion left receipts", audits, err)
	}
	if err = s.Pool.QueryRow(ctx, "SELECT count(*) FROM audit_log WHERE account_id=$1 AND action='entitlement.topup'", user.ID).Scan(&audits); err != nil || audits != 10 {
		t.Fatal("account deletion removed historical audit", audits, err)
	}
}

func TestAdminTopupBatch(t *testing.T) {
	s := testutil.Database(t)
	ctx := context.Background()
	a, admin, tokens, cookie := managementFixture(t, s)
	a.Config.Mode = "hosted"
	first := testutil.Account(t, s, "first@example.test")
	second := testutil.Account(t, s, "second@example.test")
	firstID, _ := security.ID()
	secondID, _ := security.ID()
	otherID, _ := security.ID()
	targets := []store.TopupTarget{{AccountID: first.ID, RequestID: firstID}, {AccountID: second.ID, RequestID: secondID}}
	const path = "/v1/admin/users/topups"
	post := func(list []store.TopupTarget, days int, status int, code string) string {
		t.Helper()
		input := map[string]any{"targets": list, "days": days, "note": " batch "}
		response := webRequest(t, a, "POST", path, input, csrfHeaders(a, tokens.CSRF), cookie)
		expectStatus(t, response, status, code)
		return response.Body.String()
	}
	expectStatus(t, webRequest(t, a, "POST", path, map[string]any{"targets": targets, "days": 7}, nil, cookie), 403, "csrf_required")
	a.Config.Mode = "selfhost"
	post(targets, 7, 404, "topup_disabled")
	a.Config.Mode = "hosted"
	for _, invalid := range [][]store.TopupTarget{
		nil, make([]store.TopupTarget, store.MaxTopupTargets+1),
		{targets[0], {AccountID: first.ID, RequestID: secondID}},
		{targets[0], {AccountID: second.ID, RequestID: firstID}},
		{targets[0], {AccountID: "bad", RequestID: secondID}},
	} {
		post(invalid, 7, 400, "invalid_topup_targets")
	}
	post(targets, 3651, 400, "invalid_topup")
	post([]store.TopupTarget{targets[0], {AccountID: admin.ID, RequestID: secondID}}, 7, 403, "access_denied")
	if _, err := s.Pool.Exec(ctx, "UPDATE accounts SET disabled=true WHERE id=$1", second.ID); err != nil {
		t.Fatal(err)
	}
	post(targets, 7, 403, "access_denied")
	if _, err := s.Pool.Exec(ctx, "UPDATE accounts SET disabled=false WHERE id=$1", second.ID); err != nil {
		t.Fatal(err)
	}
	// Fail only the second audit, after the first target has already been processed.
	if _, err := s.Pool.Exec(ctx, fmt.Sprintf(`CREATE FUNCTION reject_second() RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN RAISE EXCEPTION 'synthetic'; END $$; CREATE TRIGGER reject_second BEFORE INSERT ON audit_log
		FOR EACH ROW WHEN (NEW.account_id='%s') EXECUTE FUNCTION reject_second()`, second.ID)); err != nil {
		t.Fatal(err)
	}
	post(targets, 7, 500, "unavailable")
	var grants, receipts, audits int
	checkCounts := func(want int) {
		t.Helper()
		err := s.Pool.QueryRow(ctx, `SELECT (SELECT count(*) FROM entitlements WHERE account_id IN ($1,$2) AND expires_at IS NOT NULL),
			(SELECT count(*) FROM admin_topups), (SELECT count(*) FROM audit_log WHERE action='entitlement.topup')`,
			first.ID, second.ID).Scan(&grants, &receipts, &audits)
		if err != nil || grants != want || receipts != want || audits != want {
			t.Fatal("inconsistent batch", grants, receipts, audits, err)
		}
	}
	checkCounts(0)
	if _, err := s.Pool.Exec(ctx, "DROP TRIGGER reject_second ON audit_log"); err != nil {
		t.Fatal(err)
	}
	original := time.Now().UTC().Truncate(time.Microsecond).Add(45 * 24 * time.Hour)
	if _, err := s.Pool.Exec(ctx, "UPDATE entitlements SET expires_at=$2 WHERE account_id=$1", first.ID, original); err != nil {
		t.Fatal(err)
	}
	start := time.Now().UTC()
	response := post(targets, 7, 200, "")
	var result struct{ Topups []store.AdminTopup }
	if err := json.Unmarshal([]byte(response), &result); err != nil || len(result.Topups) != 2 {
		t.Fatal(response, err)
	}
	for i, receipt := range result.Topups {
		if receipt.AccountID != targets[i].AccountID || receipt.RequestID != targets[i].RequestID || receipt.Days != 7 || receipt.Note != "batch" {
			t.Fatal(receipt)
		}
	}
	week := 7 * 24 * time.Hour
	if !result.Topups[0].ExpiresAt.Equal(original.Add(week)) || result.Topups[1].ExpiresAt.Before(start.Add(week)) || result.Topups[1].ExpiresAt.After(time.Now().Add(week)) {
		t.Fatal("wrong extension base", result)
	}
	if response != post(targets, 7, 200, "") {
		t.Fatal("recovery changed original receipts")
	}
	post(targets, 8, 409, "state_conflict")
	post([]store.TopupTarget{targets[0], {AccountID: second.ID, RequestID: otherID}}, 7, 409, "state_conflict")
	checkCounts(2)
}

func TestAdminTopupDateOnlyExtendsEarlierExpiries(t *testing.T) {
	s := testutil.Database(t)
	ctx := context.Background()
	a, _, tokens, cookie := managementFixture(t, s)
	a.Config.Mode = "hosted"
	const path = "/v1/admin/users/topups"
	cutoff := time.Date(time.Now().Year()+1, 2, 28, 15, 59, 59, 0, time.UTC)
	date := cutoff.Format(time.DateOnly)
	var targets []store.TopupTarget
	for i, expiry := range []time.Time{{}, cutoff.Add(-time.Microsecond), cutoff, cutoff.Add(365 * 24 * time.Hour)} {
		account := testutil.Account(t, s, fmt.Sprintf("date-%d@example.test", i))
		if !expiry.IsZero() {
			if _, err := s.Pool.Exec(ctx, "UPDATE entitlements SET expires_at=$2 WHERE account_id=$1", account.ID, expiry); err != nil {
				t.Fatal(err)
			}
		}
		id, _ := security.ID()
		targets = append(targets, store.TopupTarget{AccountID: account.ID, RequestID: id})
	}
	post := func(input map[string]any, status int) string {
		t.Helper()
		response := webRequest(t, a, "POST", path, input, csrfHeaders(a, tokens.CSRF), cookie)
		expectStatus(t, response, status, "")
		return response.Body.String()
	}
	for _, invalid := range []string{"", "2022-01-01", "2035-02-29", date + "T10:00:00Z"} {
		post(map[string]any{"targets": targets, "target_date": invalid}, 400)
	}
	post(map[string]any{"targets": targets, "target_date": date, "days": 1}, 400)
	input := map[string]any{"targets": targets, "target_date": date}
	body := post(input, 200)
	var result struct{ Topups []store.AdminTopup }
	if err := json.Unmarshal([]byte(body), &result); err != nil || len(result.Topups) != len(targets) {
		t.Fatal(body, err)
	}
	for i, item := range result.Topups {
		want := cutoff
		if i == 3 {
			want = cutoff.Add(365 * 24 * time.Hour)
		}
		current, err := s.Entitlement(ctx, targets[i].AccountID, true)
		if err != nil || current.ExpiresAt == nil || !current.ExpiresAt.Equal(want) || !item.ExpiresAt.Equal(want) || item.Skipped != (i >= 2) || item.TargetDate != date {
			t.Fatal("wrong date grant", i, current, item, err)
		}
	}
	if _, err := s.Pool.Exec(ctx, "UPDATE entitlements SET expires_at=NULL WHERE account_id=$1", targets[2].AccountID); err != nil {
		t.Fatal(err)
	}
	if replay := post(input, 200); body != replay {
		t.Fatalf("date grant replay changed: %s / %s", body, replay)
	}
	post(map[string]any{"targets": targets, "days": 7}, 409)
	post(map[string]any{"targets": targets, "target_date": cutoff.Add(24 * time.Hour).Format(time.DateOnly)}, 409)
	var audits int
	if err := s.Pool.QueryRow(ctx, `SELECT count(*) FROM audit_log WHERE action='entitlement.topup' AND details->'after'->>'target_date'=$1`, date).Scan(&audits); err != nil || audits != 2 {
		t.Fatal("expected exactly two new grants", audits, err)
	}
	if current, err := s.Entitlement(ctx, targets[2].AccountID, true); err != nil || current.ExpiresAt != nil {
		t.Fatal("retry undid a later revocation", current, err)
	}
	requestID, _ := security.ID()
	single := map[string]any{"request_id": requestID, "target_date": date}
	response := webRequest(t, a, "POST", "/v1/admin/users/"+targets[2].AccountID+"/topups", single, csrfHeaders(a, tokens.CSRF), cookie)
	expectStatus(t, response, 200, "")
	var receipt store.AdminTopup
	if err := json.Unmarshal(response.Body.Bytes(), &receipt); err != nil || !receipt.ExpiresAt.Equal(cutoff) || receipt.Skipped {
		t.Fatal("single-account date top-up", receipt, err)
	}
}

func TestAdminTopupAuthorizationAndAuditRollback(t *testing.T) {
	s := testutil.Database(t)
	ctx := context.Background()
	a, admin, tokens, cookie := managementFixture(t, s)
	a.Config.Mode = "hosted"
	user := testutil.Account(t, s, "target@example.test")
	_, ordinary := testutil.Principal(t, s, user)
	id, _ := security.ID()
	input := map[string]any{"days": 30, "request_id": id, "note": "support"}
	path := "/v1/admin/users/" + user.ID + "/topups"
	expectStatus(t, webRequest(t, a, "POST", path, input, nil, cookie), 403, "csrf_required")
	headers := csrfHeaders(a, tokens.CSRF)
	headers["Origin"] = "https://other.example.test"
	expectStatus(t, webRequest(t, a, "POST", path, input, headers, cookie), 403, "csrf_required")
	expectStatus(t, webRequest(t, a, "POST", path, input, map[string]string{"Authorization": "Bearer " + ordinary.Access}), 403, "access_denied")
	for _, days := range []any{0, -1, 3651, 1.5, "30"} {
		input["days"] = days
		expectStatus(t, webRequest(t, a, "POST", path, input, csrfHeaders(a, tokens.CSRF), cookie), 400, "")
	}
	input["days"] = 30
	a.Config.Mode = "selfhost"
	expectStatus(t, webRequest(t, a, "POST", path, input, csrfHeaders(a, tokens.CSRF), cookie), 404, "topup_disabled")
	a.Config.Mode = "hosted"
	for _, field := range []string{"disabled", "administrator"} {
		if _, err := s.Pool.Exec(ctx, fmt.Sprintf("UPDATE accounts SET %s=true WHERE id=$1", field), user.ID); err != nil {
			t.Fatal(err)
		}
		expectStatus(t, webRequest(t, a, "POST", path, input, csrfHeaders(a, tokens.CSRF), cookie), 403, "access_denied")
		if _, err := s.Pool.Exec(ctx, fmt.Sprintf("UPDATE accounts SET %s=false WHERE id=$1", field), user.ID); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.Pool.Exec(ctx, "UPDATE accounts SET verified=false WHERE id=$1", user.ID); err != nil {
		t.Fatal(err)
	}
	expectStatus(t, webRequest(t, a, "POST", path, input, csrfHeaders(a, tokens.CSRF), cookie), 403, "access_denied")
	if _, err := s.Pool.Exec(ctx, "UPDATE accounts SET verified=true WHERE id=$1", user.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Pool.Exec(ctx, `CREATE FUNCTION reject_topup_audit() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'synthetic'; END $$; CREATE TRIGGER reject_topup_audit BEFORE INSERT ON audit_log FOR EACH ROW EXECUTE FUNCTION reject_topup_audit()`); err != nil {
		t.Fatal(err)
	}
	expectStatus(t, webRequest(t, a, "POST", path, input, csrfHeaders(a, tokens.CSRF), cookie), 500, "unavailable")
	var expiry *time.Time
	var count int
	if err := s.Pool.QueryRow(ctx, "SELECT expires_at FROM entitlements WHERE account_id=$1", user.ID).Scan(&expiry); err != nil || expiry != nil {
		t.Fatal("audit failure committed days", err)
	}
	if err := s.Pool.QueryRow(ctx, "SELECT count(*) FROM admin_topups").Scan(&count); err != nil || count != 0 {
		t.Fatal("audit failure committed receipt", err)
	}
	if _, err := s.Pool.Exec(ctx, "DROP TRIGGER reject_topup_audit ON audit_log; DROP FUNCTION reject_topup_audit()"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Pool.Exec(ctx, "UPDATE accounts SET administrator=false WHERE id=$1", admin.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Topup(ctx, admin, user.ID, id, 30, ""); err != store.ErrDenied {
		t.Fatal("stale principal retained admin permission", err)
	}
}
