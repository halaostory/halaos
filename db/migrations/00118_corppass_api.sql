-- +goose Up

-- Official government APIs that need a person to sign in with Corppass for
-- each submission (e.g. IRAS AIS-API 2.0 via APEX). Approved submissions on
-- this channel are not picked up by the worker: they run when the approver
-- completes the Corppass login.
ALTER TABLE gov_submissions DROP CONSTRAINT IF EXISTS gov_submissions_channel_check;
ALTER TABLE gov_submissions ADD CONSTRAINT gov_submissions_channel_check
    CHECK (channel IN ('api', 'email', 'browser', 'manual', 'corppass_api'));

-- One pending Corppass authorization (OAuth 2.1 + PKCE). The state is stored
-- hashed; rows are single-use and short-lived.
CREATE TABLE IF NOT EXISTS gov_oauth_states (
    state_hash VARCHAR(64) PRIMARY KEY,
    company_id BIGINT NOT NULL REFERENCES companies(id),
    submission_id BIGINT NOT NULL REFERENCES gov_submissions(id) ON DELETE CASCADE,
    user_id BIGINT NOT NULL REFERENCES users(id),
    code_verifier TEXT NOT NULL,
    params JSONB NOT NULL DEFAULT '{}',
    expires_at TIMESTAMPTZ NOT NULL,
    used_at TIMESTAMPTZ,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE INDEX IF NOT EXISTS idx_gov_oauth_states_expiry ON gov_oauth_states(expires_at);

-- +goose Down
DROP TABLE IF EXISTS gov_oauth_states;
DELETE FROM gov_submissions WHERE channel = 'corppass_api';
ALTER TABLE gov_submissions DROP CONSTRAINT IF EXISTS gov_submissions_channel_check;
ALTER TABLE gov_submissions ADD CONSTRAINT gov_submissions_channel_check
    CHECK (channel IN ('api', 'email', 'browser', 'manual'));
