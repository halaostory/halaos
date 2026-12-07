package govfiling

// IRAS AIS-API 2.0 (Submission of Employment Income Records) through APEX.
//
// The software developer (whoever runs this HalaPeople instance) registers
// one APEX application, subscribes it to the AIS API, uploads the public key
// served at /api/v1/public/apex/jwks.json and gets IRAS approval for
// production after sandbox testing. Each submission is then authorised by a
// person of the employer signing in with Corppass (OAuth 2.1 authorization
// code + PKCE). Access tokens live 5 minutes and there is no refresh token,
// so nothing is ever filed without someone at the employer logging in.
//
// Spec: IRAS "AIS-API 2.0" interface specification (go.gov.sg/aisapi2-specs),
// data items (go.gov.sg/aisapi2-dataitems) and the APEX Corppass OAuth guide
// (go.gov.sg/oauth-specs).

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"math"
	"math/big"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

// AISConfig configures the IRAS AIS-API client. Empty ClientID = disabled.
type AISConfig struct {
	Env             string // sandbox (default) or production
	ClientID        string
	APIKey          string // APEX API key (x-apex-apikey); a secret
	KeyID           string // kid of the signing key in the JWKS
	SigningKey      *ecdsa.PrivateKey
	RedirectURL     string // https://<host>/api/v1/public/corppass/callback
	SoftwareCompany string // organisation name of the APEX app owner
	SoftwareName    string
	// Endpoints (defaults depend on Env; overridable for tests).
	AuthorizeURL string
	TokenURL     string
	SubmitURL    string
}

// AISConfigFromEnv reads
//
//	IRAS_AIS_ENV                sandbox | production
//	APEX_CLIENT_ID              APEX application client ID
//	APEX_API_KEY                APEX API key (secret)
//	APEX_KEY_ID                 kid published in the JWKS
//	APEX_SIGNING_KEY_FILE       EC P-256 private key (PEM, PKCS#8 or SEC1)
//	APEX_REDIRECT_URL           Corppass redirect URL registered on APEX
//	IRAS_SOFTWARE_COMPANY_NAME  organisation name on APEX
//	IRAS_SOFTWARE_NAME          payroll software name (default HalaPeople)
func AISConfigFromEnv() (*AISConfig, error) {
	id := strings.TrimSpace(os.Getenv("APEX_CLIENT_ID"))
	if id == "" {
		return nil, nil
	}
	c := &AISConfig{
		Env: os.Getenv("IRAS_AIS_ENV"), ClientID: id, APIKey: os.Getenv("APEX_API_KEY"),
		KeyID: os.Getenv("APEX_KEY_ID"), RedirectURL: os.Getenv("APEX_REDIRECT_URL"),
		SoftwareCompany: os.Getenv("IRAS_SOFTWARE_COMPANY_NAME"), SoftwareName: os.Getenv("IRAS_SOFTWARE_NAME"),
	}
	raw, err := os.ReadFile(os.Getenv("APEX_SIGNING_KEY_FILE"))
	if err != nil {
		return nil, fmt.Errorf("APEX_SIGNING_KEY_FILE: %w", err)
	}
	if c.SigningKey, err = ParseECKey(raw); err != nil {
		return nil, err
	}
	return c, c.finish()
}

func (c *AISConfig) finish() error {
	if c.SoftwareName == "" {
		c.SoftwareName = "HalaPeople"
	}
	if c.SoftwareCompany == "" {
		c.SoftwareCompany = c.SoftwareName
	}
	auth, sub := "https://public-stg.api.gov.sg", "https://sandbox.api.gov.sg"
	if c.Env == "production" {
		auth, sub = "https://public.api.gov.sg", "https://public.api.gov.sg"
	} else {
		c.Env = "sandbox"
	}
	if c.AuthorizeURL == "" {
		c.AuthorizeURL = auth + "/oauth/cp/v2/authorize"
	}
	if c.TokenURL == "" {
		c.TokenURL = auth + "/oauth/cp/v2/token"
	}
	if c.SubmitURL == "" {
		c.SubmitURL = sub + "/iras/employment-income-records/v2/Submit"
	}
	switch {
	case c.APIKey == "":
		return errors.New("APEX_API_KEY is required")
	case c.KeyID == "":
		return errors.New("APEX_KEY_ID is required")
	case c.SigningKey == nil:
		return errors.New("APEX signing key is required")
	case !strings.HasPrefix(c.RedirectURL, "https://") && !strings.HasPrefix(c.RedirectURL, "http://localhost") && !strings.HasPrefix(c.RedirectURL, "http://127.0.0.1"):
		return errors.New("APEX_REDIRECT_URL must be an https URL registered on APEX")
	}
	return nil
}

// ParseECKey reads a P-256 private key in PEM form.
func ParseECKey(raw []byte) (*ecdsa.PrivateKey, error) {
	b, _ := pem.Decode(raw)
	if b == nil {
		return nil, errors.New("signing key: not PEM")
	}
	if k, err := x509.ParseECPrivateKey(b.Bytes); err == nil {
		return k, nil
	}
	k, err := x509.ParsePKCS8PrivateKey(b.Bytes)
	if err != nil {
		return nil, fmt.Errorf("signing key: %w", err)
	}
	ec, ok := k.(*ecdsa.PrivateKey)
	if !ok || ec.Curve != elliptic.P256() {
		return nil, errors.New("signing key must be EC P-256")
	}
	return ec, nil
}

// AISClient talks to APEX / IRAS.
type AISClient struct {
	cfg  AISConfig
	HTTP *http.Client
	now  func() time.Time
}

// NewAISClient validates cfg and returns a client.
func NewAISClient(cfg AISConfig) (*AISClient, error) {
	if err := cfg.finish(); err != nil {
		return nil, err
	}
	return &AISClient{cfg: cfg, HTTP: &http.Client{Timeout: 60 * time.Second}, now: time.Now}, nil
}

// Env is sandbox or production.
func (a *AISClient) Env() string { return a.cfg.Env }

// JWKS is the public key set APEX uses to verify client assertions.
func (a *AISClient) JWKS() map[string]any {
	pub := a.cfg.SigningKey.PublicKey
	pad := func(n *big.Int) string {
		b := make([]byte, 32)
		n.FillBytes(b)
		return base64.RawURLEncoding.EncodeToString(b)
	}
	return map[string]any{"keys": []map[string]string{{
		"kty": "EC", "crv": "P-256", "alg": "ES256", "use": "sig", "kid": a.cfg.KeyID,
		"x": pad(pub.X), "y": pad(pub.Y),
	}}}
}

// NewPKCE returns a code verifier and its S256 challenge.
func NewPKCE() (verifier, challenge string) {
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	verifier = base64.RawURLEncoding.EncodeToString(b)
	sum := sha256.Sum256([]byte(verifier))
	return verifier, base64.RawURLEncoding.EncodeToString(sum[:])
}

// AuthorizeURL is where the approver signs in with Corppass.
func (a *AISClient) AuthorizeURL(state, challenge string) string {
	v := url.Values{
		"client_id": {a.cfg.ClientID}, "redirect_uri": {a.cfg.RedirectURL}, "response_type": {"code"},
		"scope": {"EmpIncomeSub"}, "code_challenge_method": {"S256"}, "code_challenge": {challenge}, "state": {state},
	}
	return a.cfg.AuthorizeURL + "?" + v.Encode()
}

func (a *AISClient) clientAssertion() (string, error) {
	now := a.now()
	jti := make([]byte, 16)
	_, _ = rand.Read(jti)
	tok := jwt.NewWithClaims(jwt.SigningMethodES256, jwt.MapClaims{
		"iss": a.cfg.ClientID, "sub": a.cfg.ClientID, "aud": a.cfg.TokenURL,
		"jti": base64.RawURLEncoding.EncodeToString(jti), "iat": now.Unix(), "exp": now.Add(5 * time.Minute).Unix(),
	})
	tok.Header["kid"] = a.cfg.KeyID
	return tok.SignedString(a.cfg.SigningKey)
}

// ExchangeCode trades the authorization code for a 5-minute access token.
func (a *AISClient) ExchangeCode(ctx context.Context, code, verifier string) (string, error) {
	assertion, err := a.clientAssertion()
	if err != nil {
		return "", err
	}
	form := url.Values{
		"grant_type": {"authorization_code"}, "code": {code}, "redirect_uri": {a.cfg.RedirectURL},
		"client_id": {a.cfg.ClientID}, "code_verifier": {verifier},
		"client_assertion_type": {"urn:ietf:params:oauth:client-assertion-type:jwt-bearer"}, "client_assertion": {assertion},
	}
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, a.cfg.TokenURL, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := a.HTTP.Do(req)
	if err != nil {
		return "", fmt.Errorf("corppass token: %w", err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	var out struct {
		AccessToken string `json:"access_token"`
		Scope       string `json:"scope"`
		Error       string `json:"error"`
		Description string `json:"error_description"`
	}
	_ = json.Unmarshal(raw, &out)
	if resp.StatusCode >= 300 || out.AccessToken == "" {
		msg := strings.TrimSpace(out.Error + " " + out.Description)
		if msg == "" {
			msg = resp.Status
		}
		return "", fmt.Errorf("corppass token: %s", msg)
	}
	if out.Scope != "" && !strings.Contains(" "+out.Scope+" ", " EmpIncomeSub ") {
		return "", errors.New("corppass token does not carry the EmpIncomeSub scope — check the user's Corppass e-service access for IRAS employment income submission")
	}
	return out.AccessToken, nil
}

// AISFieldInfo is one validation message from IRAS.
type AISFieldInfo struct {
	Section  string `json:"section"`
	Field    string `json:"field"`
	Message  string `json:"message"`
	RecordID string `json:"recordId"`
}

// AISResponse is IRAS's answer. returnCode 10 = ok, 20 = ok with warnings,
// 30 = error, 40 = not processed because of warnings.
type AISResponse struct {
	ReturnCode string `json:"returnCode"`
	Data       struct {
		AcknowledgementCode string `json:"acknowledgementCode"`
	} `json:"data"`
	Info struct {
		MessageCode   string         `json:"messageCode"`
		Message       string         `json:"message"`
		Warnings      []AISFieldInfo `json:"warnings"`
		FieldInfoList []AISFieldInfo `json:"fieldInfoList"`
	} `json:"info"`
}

// OK reports whether IRAS accepted the request.
func (r *AISResponse) OK() bool { return r.ReturnCode == "10" || r.ReturnCode == "20" }

// Summary is a one-paragraph human description of the response.
func (r *AISResponse) Summary() string {
	var b strings.Builder
	switch r.ReturnCode {
	case "10":
		b.WriteString("IRAS accepted the records")
	case "20":
		b.WriteString("IRAS accepted the records with warnings")
	case "40":
		b.WriteString("IRAS did not process the records because of warnings")
	default:
		b.WriteString("IRAS rejected the records")
	}
	if r.Info.Message != "" {
		b.WriteString(" (" + r.Info.Message + ")")
	}
	for _, list := range [][]AISFieldInfo{r.Info.FieldInfoList, r.Info.Warnings} {
		for i, f := range list {
			if i == 20 {
				b.WriteString("; …")
				break
			}
			fmt.Fprintf(&b, "; %s.%s", f.Section, f.Field)
			if f.RecordID != "" && f.RecordID != "NA" {
				fmt.Fprintf(&b, " [record %s]", f.RecordID)
			}
			b.WriteString(": " + strings.TrimSpace(f.Message))
		}
	}
	return b.String()
}

// Submit posts the employment income records.
func (a *AISClient) Submit(ctx context.Context, token string, payload *AISRequest) (*AISResponse, error) {
	body, _ := json.Marshal(payload)
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, a.cfg.SubmitURL, bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("x-apex-apikey", a.cfg.APIKey)
	resp, err := a.HTTP.Do(req)
	if err != nil {
		return nil, fmt.Errorf("iras ais: %w", err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	var out AISResponse
	if err := json.Unmarshal(raw, &out); err != nil || out.ReturnCode == "" {
		detail := strings.TrimSpace(string(raw))
		if len(detail) > 300 {
			detail = detail[:300]
		}
		return nil, fmt.Errorf("iras ais returned %s: %s", resp.Status, detail)
	}
	return &out, nil
}

// ---------------------------------------------------------------------------
// Payload
// ---------------------------------------------------------------------------

// AISContact is the authorised person declaring the submission.
type AISContact struct {
	Name  string `json:"name"`
	Phone string `json:"phone"`
	Email string `json:"email"`
}

// AISRequest mirrors the AIS-API 2.0 request body.
type AISRequest struct {
	OrgAndSubmissionInfo        AISOrg        `json:"orgAndSubmissionInfo"`
	EmployeePersonalParticulars []AISEmployee `json:"employeePersonalParticulars"`
}

type AISOrg struct {
	ValidateOnly            bool   `json:"validateOnly"`
	BypassWarning           bool   `json:"bypassWarning"`
	IncomeYear              int    `json:"incomeYear"`
	EmployerTaxRefNumber    string `json:"employerTaxRefNumber"`
	AuthorisedPersonName    string `json:"authorisedPersonName"`
	ContactNumber           int64  `json:"contactNumber"`
	EmailAddress            string `json:"emailAddress"`
	SubmissionType          string `json:"submissionType"` // O original, A amendment
	SoftwareCompanyName     string `json:"softwareCompanyName"`
	SoftwareName            string `json:"softwareName"`
	TotalNumberIR8A         int    `json:"totalNumberIR8A"`
	AmountTotalIncomeOfIR8A int64  `json:"amountTotalIncomeOfIR8A"`
	TotalNumberOfApp8A      int    `json:"totalNumberOfApp8A"`
	TotalNumberOfApp8B      int    `json:"totalNumberOfApp8B"`
}

type AISEmployee struct {
	RecordID                     int             `json:"recordId"`
	IDType                       string          `json:"idType"`
	IDNumber                     string          `json:"idNumber"`
	Name                         string          `json:"name"`
	DateOfBirth                  string          `json:"dateOfBirth"`
	Sex                          string          `json:"sex"`
	AddressType                  string          `json:"addressType"`
	AddressLine1                 string          `json:"addressLine1"`
	AddressLine2                 string          `json:"addressLine2"`
	AddressLine3                 string          `json:"addressLine3"`
	PostalCode                   string          `json:"postalCode"`
	CountryCodeForForeignAddress string          `json:"countryCodeForForeignAddress"`
	Designation                  string          `json:"designation"`
	BankCode                     string          `json:"bankCode"`
	CommencementDate             string          `json:"commencementDate"`
	CessationDate                string          `json:"cessationDate"`
	IR8A                         AISIR8A         `json:"ir8a"`
	Appendix8A                   json.RawMessage `json:"appendix8A"`
	Appendix8B                   json.RawMessage `json:"appendix8B"`
}

// AISIR8A holds IR8A items; nil amounts are sent as null (blank).
type AISIR8A struct {
	PeriodPaymentFromDate                                 string `json:"periodPaymentFromDate"`
	PeriodPaymentToDate                                   string `json:"periodPaymentToDate"`
	Salary                                                *int64 `json:"salary"`
	Bonus                                                 *int64 `json:"bonus"`
	NonContractualBonusPaidDate                           string `json:"nonContractualBonusPaidDate"`
	DirectorFees                                          *int64 `json:"directorFees"`
	DirectorsFeesApprovalDate                             string `json:"directorsFeesApprovalDate"`
	Section45Indicator                                    string `json:"section45Indicator"`
	Allowances                                            *int64 `json:"allowances"`
	GrossCommission                                       *int64 `json:"grossCommission"`
	GratuityNoticePayExGratiaPayment                      *int64 `json:"gratuityNoticePayExGratiaPayment"`
	CompensationForLossOfOffice                           *int64 `json:"compensationForLossOfOffice"`
	CompensationForLossOfOfficeIndicator                  string `json:"compensationForLossOfOfficeIndicator"`
	PensionRetirementBenefitsAccruedFrom1993              *int64 `json:"pensionRetirementBenefitsAccruedFrom1993"`
	DesignatedPensionOrProvidentFundName                  string `json:"designatedPensionOrProvidentFundName"`
	EmployerContributionToPensionOrProvidentFundOutsideSg *int64 `json:"employerContributionToPensionOrProvidentFundOutsideSg"`
	ExcessOrVoluntaryCpfContributionByEmployer            *int64 `json:"excessOrVoluntaryCpfContributionByEmployer"`
	GainsAndProfitsFromSOGS101b                           *int64 `json:"gainsAndProfitsFromSOGS101b"`
	GainsAndProfitsUnderS101g                             *int64 `json:"gainsAndProfitsUnderS101g"`
	ValueOfBenefitsInKind                                 *int64 `json:"valueOfBenefitsInKind"`
	OthersIncome                                          *int64 `json:"othersIncome"`
	TotalIncome                                           int64  `json:"totalIncome"`
	ExemptIncomeOrIncomeSubjectToTaxRemission             *int64 `json:"exemptIncomeOrIncomeSubjectToTaxRemission"`
	ExemptOrRemissionIncomeIndicator                      string `json:"exemptOrRemissionIncomeIndicator"`
	IncomeTaxBorneByEmployerIndicator                     string `json:"incomeTaxBorneByEmployerIndicator"`
	AmountOfIncomeForTaxBorneByEmployer                   *int64 `json:"amountOfIncomeForTaxBorneByEmployer"`
	FixedAmountOfIncomeForTaxBorneByEmployee              *int64 `json:"fixedAmountOfIncomeForTaxBorneByEmployee"`
	CpfOrDesignatedFund                                   *int64 `json:"cpfOrDesignatedFund"`
	DonationsDeductedThroughSalaries                      *int64 `json:"donationsDeductedThroughSalaries"`
	ContributionsToMosqueBuildingFund                     *int64 `json:"contributionsToMosqueBuildingFund"`
	LifeInsurancePremiumThroughSalaries                   *int64 `json:"lifeInsurancePremiumThroughSalaries"`
}

// dollars drops cents (AIS amounts are whole dollars); 0 is sent as blank.
func dollars(v float64) *int64 {
	d := int64(math.Floor(v + 1e-9))
	if d <= 0 {
		return nil
	}
	return &d
}

func val(p *int64) int64 {
	if p == nil {
		return 0
	}
	return *p
}

// AISIDType maps an NRIC/FIN to the AIS ID type (1 = NRIC, 2 = FIN).
func AISIDType(id string) string {
	switch {
	case id == "":
		return ""
	case id[0] == 'S' || id[0] == 'T':
		return "1"
	case id[0] == 'F' || id[0] == 'G' || id[0] == 'M':
		return "2"
	}
	return ""
}

var digitsOnly = func(s string) string {
	return strings.Map(func(r rune) rune {
		if r >= '0' && r <= '9' {
			return r
		}
		return -1
	}, s)
}

// BuildAISRequest turns a prepared IR8A dataset into the AIS request.
// Lines that cannot be sent (no NRIC/FIN, no birth date…) are reported as
// problems; the caller must not submit while problems remain.
func BuildAISRequest(ds Dataset, contact AISContact, softwareCompany, softwareName string, validateOnly bool, amendment bool) (*AISRequest, []string) {
	var problems []string
	year, _ := strconv.Atoi(ds.Period)
	phone, _ := strconv.ParseInt(digitsOnly(contact.Phone), 10, 64)
	org := AISOrg{
		ValidateOnly: validateOnly, IncomeYear: year, EmployerTaxRefNumber: ds.EmployerIDs["uen"],
		AuthorisedPersonName: strings.TrimSpace(contact.Name), ContactNumber: phone, EmailAddress: strings.TrimSpace(contact.Email),
		SubmissionType: "O", SoftwareCompanyName: softwareCompany, SoftwareName: softwareName,
	}
	if amendment {
		org.SubmissionType = "A"
	}
	if year < 2000 {
		problems = append(problems, "the period must be an income year such as 2026")
	}
	if org.EmployerTaxRefNumber == "" {
		problems = append(problems, "the company has no UEN / IRAS tax reference number (Settings → Company)")
	}
	if org.AuthorisedPersonName == "" || phone == 0 || !strings.Contains(org.EmailAddress, "@") {
		problems = append(problems, "enter the authorised person's name, contact number and e-mail")
	}
	jan1, dec31 := fmt.Sprintf("%04d-01-01", year), fmt.Sprintf("%04d-12-31", year)
	out := &AISRequest{OrgAndSubmissionInfo: org}
	for i, l := range ds.Lines {
		f := l.Fields
		rec := AISEmployee{
			RecordID: i + 1, IDType: AISIDType(l.MemberID), IDNumber: l.MemberID, Name: displayName(l.Name),
			DateOfBirth: f["date_of_birth"], Sex: sexCode(f["gender"]), Designation: truncRunes(f["designation"], 30),
			CessationDate: f["date_of_cessation"], Appendix8A: json.RawMessage(`{}`), Appendix8B: json.RawMessage(`{}`),
		}
		if c := f["date_of_commencement"]; c >= jan1 && c <= dec31 {
			rec.CommencementDate = c
		}
		if a1, pc := strings.TrimSpace(f["address_line1"]), digitsOnly(f["postal_code"]); a1 != "" && len(pc) == 6 {
			rec.AddressType, rec.AddressLine1, rec.AddressLine2, rec.PostalCode = "L", truncRunes(a1, 40), truncRunes(strings.TrimSpace(f["address_line2"]), 40), pc
		}
		from, to := jan1, dec31
		if rec.CommencementDate != "" {
			from = rec.CommencementDate
		}
		if rec.CessationDate != "" {
			to = rec.CessationDate
		}
		ir := AISIR8A{PeriodPaymentFromDate: from, PeriodPaymentToDate: to,
			Salary: dollars(l.Amounts["gross_salary"]), Bonus: dollars(l.Amounts["bonus"]),
			CpfOrDesignatedFund: dollars(l.Amounts["cpf_employee"])}
		if f["shg_fund"] == "mbmf" {
			ir.ContributionsToMosqueBuildingFund = dollars(l.Amounts["donations"])
		} else {
			ir.DonationsDeductedThroughSalaries = dollars(l.Amounts["donations"])
		}
		ir.TotalIncome = val(ir.Salary) + val(ir.Bonus)
		rec.IR8A = ir

		who := fmt.Sprintf("%s (%s)", l.Name, l.EmployeeNo)
		switch {
		case rec.IDType == "":
			problems = append(problems, who+": no valid NRIC/FIN")
		case rec.DateOfBirth == "":
			problems = append(problems, who+": no date of birth")
		case rec.Sex == "":
			problems = append(problems, who+": sex must be male or female")
		case ir.TotalIncome <= 0:
			problems = append(problems, who+": no income in the year")
		}
		out.EmployeePersonalParticulars = append(out.EmployeePersonalParticulars, rec)
		out.OrgAndSubmissionInfo.AmountTotalIncomeOfIR8A += ir.TotalIncome
	}
	n := len(out.EmployeePersonalParticulars)
	out.OrgAndSubmissionInfo.TotalNumberIR8A = n
	switch {
	case n == 0:
		problems = append(problems, "no employees with Singapore payroll in the year")
	case n > 2000:
		problems = append(problems, "more than 2,000 records: split the submission")
	}
	return out, problems
}

// displayName turns "Tan, Mei Ling" back into "Mei Ling Tan".
func displayName(n string) string {
	if last, first, ok := strings.Cut(n, ", "); ok {
		n = first + " " + last
	}
	return truncRunes(strings.TrimSpace(n), 100)
}

func sexCode(g string) string {
	switch strings.ToLower(strings.TrimSpace(g)) {
	case "male", "m":
		return "M"
	case "female", "f":
		return "F"
	}
	return ""
}

func truncRunes(s string, n int) string {
	r := []rune(s)
	if len(r) > n {
		return string(r[:n])
	}
	return s
}
