# Singapore

HalaPeople runs Singapore payroll (CPF, SDL, self-help groups), prepares CPF and IR8A returns, and
files IR8A with IRAS through IRAS's official API. Set `country = SGP` when registering the company.

## Setup

1. **Settings → Government registration**: the UEN (also the IRAS tax reference) and the CPF
   Submission Number (CSN, e.g. `201812345K-PTE-01`). **Check with ACRA** looks the UEN up in the public
   UEN register on data.gov.sg and fills the legal name.
2. **Employee → Government IDs → Edit**: NRIC/FIN (checksum-validated), residency (citizen, SPR,
   foreigner), the date PR was granted (SPRs pay graduated rates in their first two years), and the
   self-help group fund (CDAC, MBMF, SINDA, ECF or none). Home lists people missing these.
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
| CPF monthly contributions (`cpf_contribution`) | 14th of the next month | Manual: HalaPeople prepares the per-employee OW/AW/CPF/SDL/SHG list; submit through CPF EZPay with Corppass and record the submission number. CPF Board has no public contribution API. |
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

## Other government APIs

| API | Used for | Status |
|---|---|---|
| data.gov.sg — UEN register (collection 1) | UEN check in Settings | ✅ |
| data.gov.sg — public holidays (collection 691, MOM) | Holiday sync, daily | ✅ |
| IRAS AIS-API 2.0 (APEX, Corppass) | IR8A filing | ✅ |
| IRAS AIS organisation search | Whether the employer is in the Auto-Inclusion Scheme | ⬜ Ask the employer; most with 5+ employees are |
| Singpass Myinfo | Employee onboarding prefill (NRIC, name, DOB, address, residency) | ⬜ Needs the operator's Singpass app approval; until then HR enters the SG fields on the employee page |
| CPF contribution submission | — | ⬜ No public API (EZPay only) |
| MOM work pass enquiry | — | ⬜ Web enquiry with CAPTCHA, no API; track pass expiry as an employee document |
