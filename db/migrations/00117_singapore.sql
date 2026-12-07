-- Singapore payroll: CPF, SDL and self-help group contributions, SG employee
-- and employer identifiers.

-- +goose Up
-- Employer identifiers: UEN (IRAS) and the CPF Submission Number (CSN).
ALTER TABLE companies ADD COLUMN IF NOT EXISTS uen VARCHAR(12);
ALTER TABLE companies ADD COLUMN IF NOT EXISTS cpf_csn VARCHAR(20);

-- Employee: NRIC/FIN, residency (citizen / spr / foreigner), date of PR
-- (the first two years of PR pay graduated CPF rates) and self-help group fund.
ALTER TABLE employee_profiles ADD COLUMN IF NOT EXISTS nric_fin VARCHAR(9);
ALTER TABLE employee_profiles ADD COLUMN IF NOT EXISTS sg_residency VARCHAR(10)
    CHECK (sg_residency IS NULL OR sg_residency IN ('citizen', 'spr', 'foreigner'));
ALTER TABLE employee_profiles ADD COLUMN IF NOT EXISTS sg_pr_since DATE;
ALTER TABLE employee_profiles ADD COLUMN IF NOT EXISTS sg_shg VARCHAR(10)
    CHECK (sg_shg IS NULL OR sg_shg IN ('none', 'cdac', 'mbmf', 'sinda', 'ecf'));

-- Payroll item amounts (columns, so CPF filing, the GL journal and the payroll
-- table can read them like the PH contributions).
ALTER TABLE payroll_items ADD COLUMN IF NOT EXISTS cpf_ow NUMERIC(12, 2) NOT NULL DEFAULT 0;
ALTER TABLE payroll_items ADD COLUMN IF NOT EXISTS cpf_aw NUMERIC(12, 2) NOT NULL DEFAULT 0;
ALTER TABLE payroll_items ADD COLUMN IF NOT EXISTS cpf_ee NUMERIC(12, 2) NOT NULL DEFAULT 0;
ALTER TABLE payroll_items ADD COLUMN IF NOT EXISTS cpf_er NUMERIC(12, 2) NOT NULL DEFAULT 0;
ALTER TABLE payroll_items ADD COLUMN IF NOT EXISTS sdl NUMERIC(12, 2) NOT NULL DEFAULT 0;
ALTER TABLE payroll_items ADD COLUMN IF NOT EXISTS shg NUMERIC(12, 2) NOT NULL DEFAULT 0;

-- +goose Down
ALTER TABLE payroll_items DROP COLUMN IF EXISTS shg;
ALTER TABLE payroll_items DROP COLUMN IF EXISTS sdl;
ALTER TABLE payroll_items DROP COLUMN IF EXISTS cpf_er;
ALTER TABLE payroll_items DROP COLUMN IF EXISTS cpf_ee;
ALTER TABLE payroll_items DROP COLUMN IF EXISTS cpf_aw;
ALTER TABLE payroll_items DROP COLUMN IF EXISTS cpf_ow;
ALTER TABLE employee_profiles DROP COLUMN IF EXISTS sg_shg;
ALTER TABLE employee_profiles DROP COLUMN IF EXISTS sg_pr_since;
ALTER TABLE employee_profiles DROP COLUMN IF EXISTS sg_residency;
ALTER TABLE employee_profiles DROP COLUMN IF EXISTS nric_fin;
ALTER TABLE companies DROP COLUMN IF EXISTS cpf_csn;
ALTER TABLE companies DROP COLUMN IF EXISTS uen;
