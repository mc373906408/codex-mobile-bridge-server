DROP INDEX registration_campaign_single_open;
CREATE UNIQUE INDEX registration_campaign_enabled_start ON registration_campaigns(starts_at) WHERE state = 'enabled';

ALTER TABLE registration_campaigns DROP CONSTRAINT registration_campaigns_end_reason_check;
ALTER TABLE registration_campaigns ADD CONSTRAINT registration_campaigns_end_reason_check
    CHECK (end_reason IN ('stopped','expired','exhausted','replaced'));

-- Keep requested dates intact: cancelling a future campaign restores the preceding
-- campaign's original deadline. Persist due endings before removing a started entry.
CREATE VIEW registration_campaign_schedule AS
SELECT c.*,
    CASE WHEN c.state = 'ended' THEN c.ended_at
         ELSE LEAST(c.ends_at, schedule.next_starts_at) END AS effective_ends_at,
    CASE WHEN c.state = 'ended' THEN c.end_reason
         WHEN c.state = 'draft' THEN NULL
         WHEN schedule.next_starts_at IS NOT NULL AND (c.ends_at IS NULL OR schedule.next_starts_at < c.ends_at) THEN 'replaced'
         ELSE 'expired' END AS scheduled_end_reason
FROM registration_campaigns c
LEFT JOIN (
    SELECT id, lead(starts_at) OVER (ORDER BY starts_at) AS next_starts_at
    FROM registration_campaigns WHERE state = 'enabled'
) schedule ON schedule.id = c.id;
