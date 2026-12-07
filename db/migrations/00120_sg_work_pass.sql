-- +goose Up
-- Singapore work pass (EP, S Pass, Work Permit, …) and its expiry, so the
-- compliance check can remind HR to renew before MOM's deadline.
ALTER TABLE employee_profiles ADD COLUMN IF NOT EXISTS sg_pass_type VARCHAR(10)
    CHECK (sg_pass_type IS NULL OR sg_pass_type IN ('ep', 'spass', 'wp', 'dp', 'ltvp', 'pep', 'onepass', 'other'));
ALTER TABLE employee_profiles ADD COLUMN IF NOT EXISTS sg_pass_expiry DATE;

-- +goose Down
ALTER TABLE employee_profiles DROP COLUMN IF EXISTS sg_pass_expiry;
ALTER TABLE employee_profiles DROP COLUMN IF EXISTS sg_pass_type;
