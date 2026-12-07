# Singapore

HalaPeople runs Singapore payroll (CPF, SDL, self-help groups), prepares CPF and IR8A returns, and
files IR8A with IRAS through IRAS's official API. Set `country = SGP` when registering the company.

## Setup

1. **Settings → Government registration**: the UEN (also the IRAS tax reference) and the CPF
   Submission Number (CSN, e.g. `201812345K-PTE-01`). **Check with ACRA** looks the UEN up in the public
   UEN register on data.gov.sg and fills the legal name.
2. **Employee → Government IDs → Edit**: NRIC/FIN (checksum-validated), residency (citizen, SPR,
   foreigner), the date PR was granted (SPRs pay graduated rates in their first two years), and the
   self-help group fund (CDAC, MBMF, SINDA, ECF or none). For foreigners also the work pass (EP,
   S Pass, Work Permit, …) and its expiry. Home lists people missing these.
3. Leave types (annual 7–14 days by service, sick 14, hospitalisation 60, maternity, paternity, shared
   parental, childcare) and public holidays are created with the company. **Holidays → Sync official
   holidays** adds MOM's list from data.gov.sg; the worker does the same every day at 03:00 for this year
   and next, so new years appear as soon as MOM publishes them. Holidays you edited are left alone.

## Payroll

`internal/payroll/sgcpf.go` (pure functions, unit-tested) and `country_sg.go`:

- CPF by age band (age at the end of the previous month) and rate group (full / SPR year 1 / SPR
  year 2), with the monthly ordinary-wage ceiling ($7,400 in 2025, $8,000 from 2026), the $102,000
  annual ceiling for additional wages (bonuses), the $50 / $500 / $750 wage bands, and CPF's
  rounding (total to the nearest dollar, employee share down to the dollar).
- Contributions are worked out per calendar month: a second run in the same month only adds the
  difference (month-to-date amounts are read from earlier runs).
- SDL 0.25% of total wages, minimum $2, maximum $11.25, for every employee including foreigners.
- Self-help group deduction from the CDAC / MBMF / SINDA / ECF wage tables.
- Overtime at 1.5× the hourly basic rate (12 × monthly basic / (52 × 44)); holiday pay.
- Employee CPF and SHG are deducted from pay; employer CPF and SDL are employer costs. The GL journal
  credits all four to "CPF Board payable" (account 2150 by default).

**Check the rates.** The 2025/2026 full-rate table follows CPF Board's announced changes for senior
workers. The SPR graduated-rate rows and the self-help group tables could not be re-checked against
cpf.gov.sg (it blocks automated readers). Compare them with CPF Board's current tables before the
first live run, and add a new `sgRateTables` entry when rates change rather than editing an old one.

## Filings

| Return | Due | How it is filed |
|---|---|---|
| CPF monthly contributions (`cpf_contribution`) | 14th of the next month | **Browser assist** once a company playbook is recorded and verified (below); otherwise manual: HalaPeople prepares the per-employee OW/AW/CPF/SDL/SHG list, you submit through CPF EZPay and record the submission number. CPF Board has no public contribution API. |
| IR8A employment income (`iras_ir8a`) | 1 March | **IRAS AIS-API 2.0** when configured (below), otherwise manual through myTax Portal. |

Both appear in the filing calendar, go through the pre-flight checks (NRIC/FIN checksum, residency,
employer numbers) and can be prepared by the filing autopilot.

### IR8A through the IRAS AIS-API

The filing is sent as IRAS's AIS-API 2.0 JSON (`internal/govfiling/irasais.go`): one IR8A record per
employee with salary, bonus, employee CPF, donations (CDAC/SINDA/ECF) or Mosque Building Fund
(MBMF), commencement/cessation dates, designation and local address. Amounts are whole dollars
(cents dropped).

Flow, on the Government filings page:

1. Prepare the IR8A for the income year (period `2026`). Channel: *Official API (Corppass sign-in)*.
2. **Validate with IRAS**: sign in with Corppass; IRAS checks the records (`validateOnly=true`) and its
   messages appear in the activity log. Nothing is filed.
3. **Approve**, then **Sign in with Corppass & submit**. IRAS returns an acknowledgement number, which
   is stored as the reference; IRAS also e-mails the acknowledgement to the authorised person.

Each submission needs a person of the employer to sign in: Corppass access tokens last 5 minutes and
there is no refresh token, so HalaPeople cannot file on its own. The Corppass user needs the IRAS
"Employment Income Records" e-service access in Corppass.

Server configuration (whoever operates the HalaPeople instance, as the "software developer"):

| Variable | |
|---|---|
| `IRAS_AIS_ENV` | `sandbox` (default) or `production` |
| `APEX_CLIENT_ID` | APEX application client ID (Corppass OAuth credentials) |
| `APEX_API_KEY` | APEX API key for the AIS API subscription (secret) |
| `APEX_KEY_ID` | `kid` of the signing key |
| `APEX_SIGNING_KEY_FILE` | EC P-256 private key (PEM). Its public half is served at `/api/v1/public/apex/jwks.json` — give that URL to APEX as the JWKS endpoint |
| `APEX_REDIRECT_URL` | `https://<api host>/api/v1/public/corppass/callback`, registered on the APEX app |
| `IRAS_SOFTWARE_COMPANY_NAME`, `IRAS_SOFTWARE_NAME` | Your organisation name on APEX and the software name |
| `APP_BASE_URL` | Frontend URL; the callback redirects to `/gov-filings` there |

Steps: create the APEX app and subscribe to the AIS API → test in the sandbox → ask IRAS for
production access (IRAS requires sandbox testing first; for a filing season register interest by 30
September and finish validation testing by 30 November). In sandbox mode a successful call is logged
but the return is not marked filed.

Note: IRAS's old API Marketplace (apiservices.iras.gov.sg) closes on 22 December 2026; the AIS-API 2.0
on APEX is the replacement and is what HalaPeople uses.

Not generated yet: Appendix 8A (benefits-in-kind), Appendix 8B (share gains), director's fees,
tax borne by employer. Add those on myTax Portal if they apply.

### CPF through EZPay (browser assist)

CPF Board has no contribution API, so the filing agent can drive CPF EZPay in a headless browser —
with a person at the two points that matter:

1. **Login**: the run opens EZPay and shows the **Singpass QR code** on the Government filings page
   (the screenshot refreshes every few seconds) and pings the team chat. Someone with Corppass access
   to EZPay scans it with the Singpass app. HalaPeople never stores Singpass or Corppass passwords.
2. The agent enters each employee's NRIC/FIN, ordinary wages and additional wages from the prepared
   return (`for_each_line`).
3. **Before Submit** it stops and shows the filled screen. **Confirm & submit** files it; **Stop**
   ends the run with nothing submitted. The submission number is read back as the reference.

Setting it up (once per company, and again whenever CPF changes its pages):

1. Government filings → Playbooks → choose *CPF monthly contribution* → **New**. The CPF EZPay
   template loads. Every selector marked `RECORD:` must be replaced with the real page element.
2. Run a **dry run** of a prepared CPF return. A dry run stops before the final Submit. When a step
   fails, the run log lists the visible fields and buttons on that page (`selector [type] "label"`),
   which is usually enough to fill in the next selector. Repeat until the dry run reaches the review
   page and the screenshots match the prepared figures.
3. **Mark verified.** HalaPeople refuses to verify a playbook that still has `RECORD:` placeholders,
   and unverified playbooks only do dry runs. Until a verified playbook exists the return stays on the
   manual channel.

What this does not do: solve CAPTCHAs, log in without a person, or submit without the confirm step.
Check CPF's and Singpass's terms of use for automated access before turning it on; we could not
read them from here.

## Work passes

For foreign employees, set the pass type and expiry on the employee (Government IDs → Edit). The
daily compliance check (`cmd/worker/compliance.go`, `work_pass_expiry`) raises a reminder from 90
days before expiry (MOM accepts renewals from 3 months before), high from 30 days, critical once
expired; Home lists passes expiring within 90 days. MOM's work pass enquiry has a CAPTCHA and no API,
so the date is entered by HR (or will come from Myinfo `passexpirydate` once Myinfo is live).

## Singpass Myinfo — application checklist for ops

Myinfo (v5) would prefill new hires' particulars during self-onboarding. The integration code is
written once the app is approved on staging; this is what the application needs. Source:
docs.developer.singpass.gov.sg (December 2026).

**Before applying**

- [ ] The applying organisation is Singapore-registered (ACRA). Have the UEN and registration details.
- [ ] Find your Corppass admin (corppass.gov.sg → Services → Find your Corppass Admin) and have them
      give your Singpass account access to the **Singpass Developer Portal**
      (developer.singpass.gov.sg). Accept the Singpass Service Agreement there and check the price
      plan under Billing → Pricing Plan. The scopes below are **Myinfo Standard** (no CPF or
      NOA data, which would be Myinfo Plus).
- [ ] Generate two EC P-256 keys on the API server (never in the repo or in env values):
      `openssl ecparam -name prime256v1 -genkey -noout -out singpass-sig.pem` and the same for
      `singpass-enc.pem`. Set `SINGPASS_SIG_KEY_FILE`, `SINGPASS_ENC_KEY_FILE`, `SINGPASS_SIG_KID`,
      `SINGPASS_ENC_KID` (distinct kids, e.g. `hp-sig-2026`, `hp-enc-2026`). HalaPeople then serves
      the public JWKS (signing key `ES256`, encryption key `ECDH-ES+A256KW`, no private part).

**App configuration on the portal (staging first, then production)**

| Field | Value |
|---|---|
| App name & purpose | HalaPeople — employee onboarding |
| Use case description | Employers using HalaPeople invite new hires to a self-onboarding form; the new hire may choose Myinfo to fill in their particulars instead of typing them and uploading their NRIC/pass. Data is shown to the new hire before they submit and only kept if they submit. |
| Site URL | `https://<frontend host>` (no IP addresses) |
| Redirect URL | `https://<api host>/api/v1/public/myinfo/callback` |
| Token-based authentication | JWKS endpoint: `https://<api host>/api/v1/public/singpass/jwks.json` |
| Allowed scopes | `uinfin`, `name`, `sex`, `dob`, `nationality`, `residentialstatus`, `regadd`, `mobileno`, `email`, `passtype`, `passstatus`, `passexpirydate` |

Justification per scope (Singpass reviews each production scope):

| Scope | Why HalaPeople needs it |
|---|---|
| `uinfin` | CPF contributions and IR8A are filed against the NRIC/FIN |
| `name`, `dob`, `sex` | Employee record; CPF rates depend on age |
| `nationality`, `residentialstatus` | CPF applies only to citizens and PRs, with graduated rates for new PRs |
| `regadd` | Address on the IR8A return |
| `mobileno`, `email` | Contact details (stay editable) |
| `passtype`, `passstatus`, `passexpirydate` | Work pass tracking and renewal reminders for foreign employees |

**Rules the onboarding page must follow (Myinfo key principles)**

- Manual entry and document upload stay available; Myinfo is an option, labelled for SC/PR/FIN.
- Show every retrieved item as-is; government data is read-only, `mobileno` and `email` editable.
- Request only these scopes, for this one purpose; discard the data if the form is not submitted.
- Before 31 December 2026 every Singpass integration must be FAPI 2.0 compliant (PAR, DPoP,
  encrypted ID token and userinfo); the integration will be written to FAPI 2.0 from the start.
- Rotate the keys at least yearly: add the new key with a new kid, wait an hour, then switch.

Test on staging with the Myinfo test personas before asking for production.

## Other government APIs

| API | Used for | Status |
|---|---|---|
| data.gov.sg — UEN register (collection 1) | UEN check in Settings | ✅ |
| data.gov.sg — public holidays (collection 691, MOM) | Holiday sync, daily | ✅ |
| IRAS AIS-API 2.0 (APEX, Corppass) | IR8A filing | ✅ |
| IRAS AIS organisation search | Whether the employer is in the Auto-Inclusion Scheme | ⬜ Ask the employer; most with 5+ employees are |
| Singpass Myinfo | Employee onboarding prefill (NRIC, name, DOB, address, residency, pass) | 🟡 JWKS endpoint ready; app being applied for (checklist above); prefill built after staging approval |
| CPF contribution submission | CPF monthly return | 🟡 No public API; browser assist with Singpass QR hand-off and confirm-before-submit, after the playbook is recorded |
| MOM work pass enquiry | — | ⬜ Web enquiry with CAPTCHA, no API; pass type and expiry entered by HR, reminders at 90/30 days |
