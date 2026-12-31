ALTER TABLE admin_topups
    ALTER COLUMN days DROP NOT NULL,
    ADD COLUMN target_date date,
    ADD CONSTRAINT topup_one_mode CHECK ((days IS NULL) <> (target_date IS NULL));
