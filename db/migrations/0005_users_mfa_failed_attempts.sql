-- The failed-step-up cap lives on the pending token, and beginMFAStepUp mints a
-- fresh token on every password login, so somebody holding the password but not
-- the second factor clears the cap by logging in again. These two columns hold
-- the same count on the account, where a new token cannot reach it.
--
-- Defaulted rather than bare NOT NULL so the previous release still runs: it
-- names its columns in every users INSERT and mentions neither of these. No
-- IF NOT EXISTS; 0001 was the last migration allowed one. See ADR 0009.
ALTER TABLE users ADD COLUMN mfa_failed_attempts INTEGER NOT NULL DEFAULT 0;

-- Nullable because "has never failed a step-up" is not a time. It anchors the
-- window: a failure older than auth.MFAAccountWindow stops counting.
ALTER TABLE users ADD COLUMN mfa_failed_at TIMESTAMPTZ;
