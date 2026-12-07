-- +goose Up

-- What a waiting browser run needs from a person:
--   input   — type something (CAPTCHA, OTP)
--   action  — do something on the screen shown (scan the Singpass login QR);
--             the screenshot is refreshed while waiting
--   confirm — check the screen and confirm the final submit
ALTER TABLE gov_human_requests ADD COLUMN IF NOT EXISTS kind VARCHAR(10) NOT NULL DEFAULT 'input'
    CHECK (kind IN ('input', 'action', 'confirm'));

-- +goose Down
ALTER TABLE gov_human_requests DROP COLUMN IF EXISTS kind;
