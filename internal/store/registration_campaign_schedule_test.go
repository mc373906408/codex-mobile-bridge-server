package store_test

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/mc373906408/codex-mobile-bridge-server/internal/store"
	"github.com/mc373906408/codex-mobile-bridge-server/internal/testutil"
)

// Override time only inside the test schema, as in the single-period boundary test.
func campaignClock(t *testing.T, s *store.Store) (time.Time, func(time.Time)) {
	t.Helper()
	ctx := context.Background()
	if _, err := s.Pool.Exec(ctx, `CREATE TABLE campaign_test_clock(stamp timestamptz NOT NULL);
		INSERT INTO campaign_test_clock VALUES(date_trunc('second',clock_timestamp()));
		CREATE FUNCTION clock_timestamp() RETURNS timestamptz LANGUAGE sql VOLATILE AS 'SELECT stamp FROM campaign_test_clock'`); err != nil {
		t.Fatal(err)
	}
	config := s.Pool.Config()
	config.ConnConfig.RuntimeParams["search_path"] += ",pg_catalog"
	pool, err := pgxpool.NewWithConfig(ctx, config)
	if err != nil {
		t.Fatal(err)
	}
	s.Pool.Close()
	s.Pool = pool
	var now time.Time
	if err = s.Pool.QueryRow(ctx, "SELECT clock_timestamp()").Scan(&now); err != nil {
		t.Fatal(err)
	}
	return now, func(stamp time.Time) {
		t.Helper()
		if _, err := s.Pool.Exec(ctx, "UPDATE campaign_test_clock SET stamp=$1", stamp); err != nil {
			t.Fatal(err)
		}
	}
}

func scheduleCampaign(t *testing.T, s *store.Store, p store.Principal, in store.CampaignInput) store.RegistrationCampaign {
	t.Helper()
	c, err := s.CreateRegistrationCampaign(context.Background(), p, in)
	if err != nil {
		t.Fatal(err)
	}
	c, err = s.ChangeRegistrationCampaign(context.Background(), p, c.ID, "activate", store.CampaignInput{})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func expectCampaignGrant(t *testing.T, s *store.Store, login, campaign string) store.Account {
	t.Helper()
	a := completeSignup(t, s, login)
	var id string
	if err := s.Pool.QueryRow(context.Background(), "SELECT COALESCE((SELECT campaign_id::text FROM registration_campaign_grants WHERE account_id=$1),'')", a.ID).Scan(&id); err != nil || id != campaign {
		t.Fatalf("grant for %s = %q, want %q: %v", login, id, campaign, err)
	}
	return a
}

func TestRegistrationCampaignScheduledReplacementBoundaries(t *testing.T) {
	s := testutil.Database(t)
	ctx := context.Background()
	p := campaignAdmin(t, s)
	now, setTime := campaignClock(t, s)
	start, end, originalEnd := now.Add(time.Minute), now.Add(2*time.Minute), now.Add(time.Hour)
	old := configureCampaign(t, s, p, store.CampaignInput{Name: "current", Days: 7, EndsAt: &originalEnd})
	first := expectCampaignGrant(t, s, "original@example.test", old)
	previous, _ := s.Entitlement(ctx, first.ID, true)
	next, err := s.CreateRegistrationCampaign(ctx, p, store.CampaignInput{Name: "next", Days: 3, StartsAt: &start, EndsAt: &end})
	if err != nil {
		t.Fatal(err)
	}
	expectCampaignGrant(t, s, "draft-still-current@example.test", old)
	if _, err = s.ChangeRegistrationCampaign(ctx, p, next.ID, "activate", store.CampaignInput{}); err != nil {
		t.Fatal(err)
	}
	var state string
	var configuredEnd, effectiveEnd time.Time
	if err = s.Pool.QueryRow(ctx, "SELECT state,ends_at,effective_ends_at FROM registration_campaign_schedule WHERE id=$1", old).Scan(&state, &configuredEnd, &effectiveEnd); err != nil || state != "enabled" || !configuredEnd.Equal(originalEnd) || !effectiveEnd.Equal(start) {
		t.Fatal("scheduling changed current campaign early", state, configuredEnd, effectiveEnd, err)
	}
	for i, stamp := range []time.Time{start.Add(-time.Microsecond), start, end.Add(-time.Microsecond), end} {
		setTime(stamp)
		want := []string{old, next.ID, next.ID, ""}[i]
		expectCampaignGrant(t, s, fmt.Sprintf("scheduled-boundary-%d@example.test", i), want)
	}
	var reason string
	var ended time.Time
	if err = s.Pool.QueryRow(ctx, "SELECT state,end_reason,ended_at FROM registration_campaigns WHERE id=$1", old).Scan(&state, &reason, &ended); err != nil || state != "ended" || reason != "replaced" || !ended.Equal(start) {
		t.Fatal("previous campaign did not end at replacement", state, reason, ended, err)
	}
	after, _ := s.Entitlement(ctx, first.ID, true)
	if !after.ExpiresAt.Equal(*previous.ExpiresAt) {
		t.Fatal("replacement changed issued service")
	}
	setTime(end.Add(time.Minute))
	expectCampaignGrant(t, s, "no-revival@example.test", "")
}

func TestRegistrationCampaignCancelScheduleBeforeOrAfterStart(t *testing.T) {
	for _, before := range []bool{true, false} {
		t.Run(fmt.Sprintf("before=%v", before), func(t *testing.T) {
			s := testutil.Database(t)
			ctx := context.Background()
			p := campaignAdmin(t, s)
			now, setTime := campaignClock(t, s)
			start := now.Add(time.Minute)
			old := configureCampaign(t, s, p, store.CampaignInput{Name: "current", Days: 7})
			next := scheduleCampaign(t, s, p, store.CampaignInput{Name: "next", Days: 3, StartsAt: &start})
			if before {
				setTime(start.Add(-time.Microsecond))
			} else {
				setTime(start)
			}
			if _, err := s.ChangeRegistrationCampaign(ctx, p, next.ID, "stop", store.CampaignInput{}); err != nil {
				t.Fatal(err)
			}
			setTime(start.Add(time.Second))
			want := ""
			if before {
				want = old
			}
			expectCampaignGrant(t, s, "after-cancel@example.test", want)
		})
	}
}

func TestRegistrationCampaignOutOfOrderAndIdlePeriodsDoNotRevive(t *testing.T) {
	s := testutil.Database(t)
	ctx := context.Background()
	p := campaignAdmin(t, s)
	now, setTime := campaignClock(t, s)
	first := configureCampaign(t, s, p, store.CampaignInput{Name: "first", Days: 7})
	secondStart, thirdStart, thirdEnd := now.Add(time.Minute), now.Add(2*time.Minute), now.Add(3*time.Minute)
	third := scheduleCampaign(t, s, p, store.CampaignInput{Name: "third", Days: 3, StartsAt: &thirdStart, EndsAt: &thirdEnd})
	second := scheduleCampaign(t, s, p, store.CampaignInput{Name: "second", Days: 5, StartsAt: &secondStart})
	for id, want := range map[string]time.Time{first: secondStart, second.ID: thirdStart, third.ID: thirdEnd} {
		var deadline time.Time
		if err := s.Pool.QueryRow(ctx, "SELECT effective_ends_at FROM registration_campaign_schedule WHERE id=$1", id).Scan(&deadline); err != nil || !deadline.Equal(want) {
			t.Fatal("creation order changed schedule", id, deadline, want, err)
		}
	}
	setTime(thirdEnd)
	expectCampaignGrant(t, s, "after-idle-periods@example.test", "")
	var enabled, endedAudits int
	if err := s.Pool.QueryRow(ctx, "SELECT count(*) FROM registration_campaigns WHERE state='enabled'").Scan(&enabled); err != nil || enabled != 0 {
		t.Fatal("idle predecessor revived", enabled, err)
	}
	if err := s.Pool.QueryRow(ctx, "SELECT count(*) FROM audit_log WHERE action='campaign.end'").Scan(&endedAudits); err != nil || endedAudits != 3 {
		t.Fatal("missing due endings", endedAudits, err)
	}
	expectCampaignGrant(t, s, "after-idle-retry@example.test", "")
	if err := s.Pool.QueryRow(ctx, "SELECT count(*) FROM audit_log WHERE action='campaign.end'").Scan(&endedAudits); err != nil || endedAudits != 3 {
		t.Fatal("duplicate ending audit", endedAudits, err)
	}
}

func TestRegistrationCampaignConcurrentScheduleStartConflict(t *testing.T) {
	s := testutil.Database(t)
	ctx := context.Background()
	p := campaignAdmin(t, s)
	start := time.Now().Add(time.Hour).Truncate(time.Second)
	var drafts []store.RegistrationCampaign
	for range 6 {
		c, err := s.CreateRegistrationCampaign(ctx, p, store.CampaignInput{Name: "same start", Days: 7, StartsAt: &start})
		if err != nil {
			t.Fatal(err)
		}
		drafts = append(drafts, c)
	}
	results := make(chan error, len(drafts))
	var wg sync.WaitGroup
	for _, c := range drafts {
		wg.Go(func() {
			_, err := s.ChangeRegistrationCampaign(ctx, p, c.ID, "activate", store.CampaignInput{})
			results <- err
		})
	}
	wg.Wait()
	close(results)
	success, conflicts := 0, 0
	for err := range results {
		if err == nil {
			success++
		} else if errors.Is(err, store.ErrCampaignStartConflict) {
			conflicts++
		} else {
			t.Fatal(err)
		}
	}
	if success != 1 || conflicts != len(drafts)-1 {
		t.Fatal("same start has ambiguous winner", success, conflicts)
	}
}

func TestRegistrationCampaignImmediateReplacementAuditRollback(t *testing.T) {
	s := testutil.Database(t)
	ctx := context.Background()
	p := campaignAdmin(t, s)
	now, setTime := campaignClock(t, s)
	old := configureCampaign(t, s, p, store.CampaignInput{Name: "current", Days: 7})
	past := now.Add(-time.Hour)
	next, err := s.CreateRegistrationCampaign(ctx, p, store.CampaignInput{Name: "immediate", Days: 3, StartsAt: &past})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.Pool.Exec(ctx, `CREATE FUNCTION reject_replacement_audit() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN
		IF NEW.action='campaign.end' THEN RAISE EXCEPTION 'synthetic replacement failure'; END IF; RETURN NEW; END $$;
		CREATE TRIGGER reject_replacement_audit BEFORE INSERT ON audit_log FOR EACH ROW EXECUTE FUNCTION reject_replacement_audit()`); err != nil {
		t.Fatal(err)
	}
	setTime(now.Add(time.Second))
	if _, err = s.ChangeRegistrationCampaign(ctx, p, next.ID, "activate", store.CampaignInput{}); err == nil {
		t.Fatal("replacement ignored audit failure")
	}
	var oldState, nextState string
	if err = s.Pool.QueryRow(ctx, "SELECT (SELECT state FROM registration_campaigns WHERE id=$1),(SELECT state FROM registration_campaigns WHERE id=$2)", old, next.ID).Scan(&oldState, &nextState); err != nil || oldState != "enabled" || nextState != "draft" {
		t.Fatal("failed replacement changed campaigns", oldState, nextState, err)
	}
	if _, err = s.Pool.Exec(ctx, "DROP TRIGGER reject_replacement_audit ON audit_log; DROP FUNCTION reject_replacement_audit()"); err != nil {
		t.Fatal(err)
	}
	active, err := s.ChangeRegistrationCampaign(ctx, p, next.ID, "activate", store.CampaignInput{})
	if err != nil || !active.StartsAt.Equal(now.Add(time.Second)) {
		t.Fatal("immediate replacement used a retroactive start", active, err)
	}
	expectCampaignGrant(t, s, "immediate-replacement@example.test", next.ID)
}

func TestRegistrationCampaignReplacementExhaustionDoesNotRevive(t *testing.T) {
	s := testutil.Database(t)
	ctx := context.Background()
	p := campaignAdmin(t, s)
	now, setTime := campaignClock(t, s)
	old := configureCampaign(t, s, p, store.CampaignInput{Name: "current", Days: 7})
	start := now.Add(time.Minute)
	limit := 1
	next := scheduleCampaign(t, s, p, store.CampaignInput{Name: "one place", Days: 3, StartsAt: &start, MaxGrants: &limit})
	setTime(start)
	expectCampaignGrant(t, s, "last-place@example.test", next.ID)
	expectCampaignGrant(t, s, "after-last-place@example.test", "")
	var oldReason, nextReason string
	if err := s.Pool.QueryRow(ctx, "SELECT (SELECT end_reason FROM registration_campaigns WHERE id=$1),(SELECT end_reason FROM registration_campaigns WHERE id=$2)", old, next.ID).Scan(&oldReason, &nextReason); err != nil || oldReason != "replaced" || nextReason != "exhausted" {
		t.Fatal("exhaustion lost replacement boundary", oldReason, nextReason, err)
	}
}

func TestRegistrationCampaignMigrationPreservesLiveHistory(t *testing.T) {
	s := testutil.Database(t)
	ctx := context.Background()
	p := campaignAdmin(t, s)
	old := configureCampaign(t, s, p, store.CampaignInput{Name: "existing period", Days: 7})
	a := expectCampaignGrant(t, s, "before-upgrade@example.test", old)
	// Restore the deployed single-open schema around a real campaign and grant.
	if _, err := s.Pool.Exec(ctx, `DROP VIEW registration_campaign_schedule;
		DROP INDEX registration_campaign_enabled_start;
		CREATE UNIQUE INDEX registration_campaign_single_open ON registration_campaigns ((true)) WHERE state<>'ended';
		ALTER TABLE registration_campaigns DROP CONSTRAINT registration_campaigns_end_reason_check;
		ALTER TABLE registration_campaigns ADD CONSTRAINT registration_campaigns_end_reason_check CHECK (end_reason IN ('stopped','expired','exhausted'));
		DELETE FROM schema_migrations WHERE name='009_registration_campaign_schedule.sql'`); err != nil {
		t.Fatal(err)
	}
	fingerprint := func() string {
		t.Helper()
		var value string
		if err := s.Pool.QueryRow(ctx, `SELECT jsonb_build_object(
			'campaign',(SELECT to_jsonb(c) FROM registration_campaigns c WHERE id=$1),
			'grant',(SELECT to_jsonb(g) FROM registration_campaign_grants g WHERE account_id=$2),
			'entitlement',(SELECT to_jsonb(e) FROM entitlements e WHERE account_id=$2))::text`, old, a.ID).Scan(&value); err != nil {
			t.Fatal(err)
		}
		return value
	}
	before := fingerprint()
	for range 2 {
		if err := s.Migrate(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if fingerprint() != before {
		t.Fatal("migration rewrote current campaign, grant or service")
	}
	if _, err := s.CreateRegistrationCampaign(ctx, p, store.CampaignInput{Name: "next draft", Days: 3}); err != nil {
		t.Fatal("upgraded live campaign blocks next draft", err)
	}
	expectCampaignGrant(t, s, "after-upgrade@example.test", old)
}

func TestRegistrationCampaignActivationAndRegistrationSerialize(t *testing.T) {
	s := testutil.Database(t)
	ctx := context.Background()
	p := campaignAdmin(t, s)
	old := configureCampaign(t, s, p, store.CampaignInput{Name: "current", Days: 7})
	next, err := s.CreateRegistrationCampaign(ctx, p, store.CampaignInput{Name: "replacement", Days: 3})
	if err != nil {
		t.Fatal(err)
	}
	proof := signupProof(t, s, "switch-race@example.test")
	var wg sync.WaitGroup
	wg.Go(func() {
		if _, err := s.ChangeRegistrationCampaign(ctx, p, next.ID, "activate", store.CampaignInput{}); err != nil {
			t.Error(err)
		}
	})
	wg.Go(func() {
		if _, err := s.CompleteRegistration(ctx, "switch-race@example.test", proof.Token, "synthetic-hash", emailConfig()); err != nil {
			t.Error(err)
		}
	})
	wg.Wait()
	var count, invalid int
	if err := s.Pool.QueryRow(ctx, `SELECT count(*),count(*) FILTER (WHERE
		(g.campaign_id=$1 AND g.granted_at>=c.ended_at) OR
		(g.campaign_id=$2 AND g.granted_at<c.starts_at))
		FROM registration_campaign_grants g JOIN registration_campaigns c ON c.id=g.campaign_id`, old, next.ID).Scan(&count, &invalid); err != nil || count != 1 || invalid != 0 {
		t.Fatal("concurrent switch granted outside campaign window", count, invalid, err)
	}
	expectCampaignGrant(t, s, "after-switch-race@example.test", next.ID)
}
