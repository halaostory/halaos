package govfiling

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/golang-jwt/jwt/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/halaostory/halaos/internal/auth"
	"github.com/halaostory/halaos/internal/store"
)

func ir8aDataset() Dataset {
	return Dataset{
		FormCode: "iras_ir8a", Period: "2026", EmployerIDs: map[string]string{"uen": "201812345K"},
		Lines: []Line{
			{EmployeeNo: "E1", Name: "Tan, Mei Ling", MemberID: "S1234567D",
				Amounts: map[string]float64{"gross_salary": 60000.75, "bonus": 5000, "cpf_employee": 13000.4, "donations": 12},
				Fields: map[string]string{"date_of_birth": "1990-02-03", "gender": "female", "date_of_commencement": "2020-01-06",
					"designation": "Engineer", "shg_fund": "cdac", "address_line1": "Blk 123 Choa Chu Kang Rd #10-01", "postal_code": "670123"}},
			{EmployeeNo: "E2", Name: "Rahman, Ali", MemberID: "G1234567X",
				Amounts: map[string]float64{"gross_salary": 30000, "cpf_employee": 0, "donations": 6.5},
				Fields: map[string]string{"date_of_birth": "1985-07-01", "gender": "male", "date_of_commencement": "2026-03-02",
					"date_of_cessation": "2026-09-30", "shg_fund": "mbmf"}},
		},
	}
}

func TestBuildAISRequest(t *testing.T) {
	req, problems := BuildAISRequest(ir8aDataset(), AISContact{Name: "Jane Lim", Phone: "+65 9123 4567", Email: "hr@example.sg"}, "Acme Pte Ltd", "HalaPeople", true, false)
	if len(problems) > 0 {
		t.Fatalf("problems: %v", problems)
	}
	o := req.OrgAndSubmissionInfo
	if !o.ValidateOnly || o.IncomeYear != 2026 || o.EmployerTaxRefNumber != "201812345K" || o.ContactNumber != 6591234567 ||
		o.SubmissionType != "O" || o.TotalNumberIR8A != 2 || o.AmountTotalIncomeOfIR8A != 95000 {
		t.Fatalf("org %+v", o)
	}
	a, b := req.EmployeePersonalParticulars[0], req.EmployeePersonalParticulars[1]
	if a.IDType != "1" || a.Name != "Mei Ling Tan" || a.Sex != "F" || a.AddressType != "L" || a.PostalCode != "670123" ||
		a.CommencementDate != "" || a.IR8A.PeriodPaymentFromDate != "2026-01-01" || a.IR8A.PeriodPaymentToDate != "2026-12-31" ||
		*a.IR8A.Salary != 60000 || *a.IR8A.Bonus != 5000 || a.IR8A.TotalIncome != 65000 || *a.IR8A.CpfOrDesignatedFund != 13000 ||
		*a.IR8A.DonationsDeductedThroughSalaries != 12 || a.IR8A.ContributionsToMosqueBuildingFund != nil {
		t.Fatalf("record 1 %+v %+v", a, a.IR8A)
	}
	if b.IDType != "2" || b.RecordID != 2 || b.CommencementDate != "2026-03-02" || b.IR8A.PeriodPaymentFromDate != "2026-03-02" ||
		b.IR8A.PeriodPaymentToDate != "2026-09-30" || b.IR8A.Bonus != nil || b.IR8A.CpfOrDesignatedFund != nil ||
		*b.IR8A.ContributionsToMosqueBuildingFund != 6 || b.AddressType != "" {
		t.Fatalf("record 2 %+v %+v", b, b.IR8A)
	}
	// Blank amounts go out as null and appendices as {} (as in IRAS's sample).
	raw, _ := json.Marshal(req)
	for _, want := range []string{`"bonus":null`, `"appendix8A":{}`, `"directorFees":null`, `"validateOnly":true`} {
		if !strings.Contains(string(raw), want) {
			t.Errorf("payload lacks %s", want)
		}
	}

	ds := ir8aDataset()
	ds.Lines[1].MemberID = ""
	ds.Lines[0].Fields["date_of_birth"] = ""
	delete(ds.EmployerIDs, "uen")
	_, problems = BuildAISRequest(ds, AISContact{}, "A", "B", false, true)
	if len(problems) != 4 {
		t.Fatalf("want 4 problems, got %v", problems)
	}
}

// fakeAPEX imitates the Corppass token endpoint and the AIS submit API.
type fakeAPEX struct {
	t        *testing.T
	key      *ecdsa.PublicKey
	clientID string
	mu       sync.Mutex
	codes    map[string]string // code → expected PKCE challenge
	payloads []AISRequest
	answer   func(AISRequest) AISResponse
	srv      *httptest.Server
}

func newFakeAPEX(t *testing.T, key *ecdsa.PublicKey) *fakeAPEX {
	f := &fakeAPEX{t: t, key: key, clientID: "STG-HALA", codes: map[string]string{}}
	f.answer = func(r AISRequest) AISResponse {
		var out AISResponse
		out.ReturnCode = "10"
		if !r.OrgAndSubmissionInfo.ValidateOnly {
			out.Data.AcknowledgementCode = "1500003994"
		}
		return out
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/oauth/cp/v2/token", f.token)
	mux.HandleFunc("/iras/employment-income-records/v2/Submit", f.submit)
	f.srv = httptest.NewServer(mux)
	t.Cleanup(f.srv.Close)
	return f
}

// authorize stands in for the Corppass login: it issues a code bound to the challenge.
func (f *fakeAPEX) authorize(authURL string) (code, state string) {
	u, _ := url.Parse(authURL)
	q := u.Query()
	if q.Get("client_id") != f.clientID || q.Get("scope") != "EmpIncomeSub" || q.Get("code_challenge_method") != "S256" || q.Get("response_type") != "code" {
		f.t.Fatalf("bad authorize url %s", authURL)
	}
	code = fmt.Sprintf("code-%d", time.Now().UnixNano())
	f.mu.Lock()
	f.codes[code] = q.Get("code_challenge")
	f.mu.Unlock()
	return code, q.Get("state")
}

func (f *fakeAPEX) token(w http.ResponseWriter, r *http.Request) {
	_ = r.ParseForm()
	fail := func(msg string) {
		w.WriteHeader(400)
		_ = json.NewEncoder(w).Encode(map[string]string{"error": "invalid_request", "error_description": msg})
	}
	f.mu.Lock()
	challenge, ok := f.codes[r.Form.Get("code")]
	delete(f.codes, r.Form.Get("code"))
	f.mu.Unlock()
	if !ok {
		fail("unknown code")
		return
	}
	sum := sha256.Sum256([]byte(r.Form.Get("code_verifier")))
	if base64.RawURLEncoding.EncodeToString(sum[:]) != challenge {
		fail("pkce mismatch")
		return
	}
	if r.Form.Get("grant_type") != "authorization_code" || r.Form.Get("client_assertion_type") != "urn:ietf:params:oauth:client-assertion-type:jwt-bearer" {
		fail("grant")
		return
	}
	tok, err := jwt.Parse(r.Form.Get("client_assertion"), func(tk *jwt.Token) (any, error) {
		if tk.Header["kid"] != "key-1" {
			return nil, fmt.Errorf("kid %v", tk.Header["kid"])
		}
		return f.key, nil
	}, jwt.WithValidMethods([]string{"ES256"}), jwt.WithAudience(f.srv.URL+"/oauth/cp/v2/token"), jwt.WithIssuer(f.clientID), jwt.WithSubject(f.clientID))
	if err != nil || !tok.Valid {
		fail(fmt.Sprint("assertion: ", err))
		return
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "tok-" + r.Form.Get("code"), "token_type": "Bearer", "expires_in": 299, "scope": "EmpIncomeSub"})
}

func (f *fakeAPEX) submit(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("x-apex-apikey") != "apikey-123" || !strings.HasPrefix(r.Header.Get("Authorization"), "Bearer tok-") {
		w.WriteHeader(401)
		_, _ = w.Write([]byte(`{"message":"unauthorized"}`))
		return
	}
	var req AISRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		w.WriteHeader(400)
		return
	}
	f.mu.Lock()
	f.payloads = append(f.payloads, req)
	f.mu.Unlock()
	_ = json.NewEncoder(w).Encode(f.answer(req))
}

func newTestAIS(t *testing.T, env string) (*AISClient, *fakeAPEX) {
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	f := newFakeAPEX(t, &key.PublicKey)
	c, err := NewAISClient(AISConfig{
		Env: env, ClientID: f.clientID, APIKey: "apikey-123", KeyID: "key-1", SigningKey: key,
		RedirectURL: "http://localhost/api/v1/public/corppass/callback", SoftwareCompany: "Acme Software Pte Ltd",
		AuthorizeURL: f.srv.URL + "/oauth/cp/v2/authorize", TokenURL: f.srv.URL + "/oauth/cp/v2/token",
		SubmitURL: f.srv.URL + "/iras/employment-income-records/v2/Submit",
	})
	if err != nil {
		t.Fatal(err)
	}
	return c, f
}

func TestAISClient_JWKSAndErrors(t *testing.T) {
	c, f := newTestAIS(t, "sandbox")
	k := c.JWKS()["keys"].([]map[string]string)[0]
	if k["kid"] != "key-1" || k["crv"] != "P-256" || len(k["x"]) != 43 || len(k["y"]) != 43 {
		t.Fatalf("jwks %v", k)
	}
	if _, err := c.ExchangeCode(context.Background(), "nope", "v"); err == nil || !strings.Contains(err.Error(), "unknown code") {
		t.Fatalf("want token error, got %v", err)
	}
	f.answer = func(AISRequest) AISResponse {
		var out AISResponse
		out.ReturnCode, out.Info.Message = "30", "Arguments error"
		out.Info.FieldInfoList = []AISFieldInfo{{Section: "IR8A", Field: "PeriodPaymentFromDate", Message: "This field cannot be blank.", RecordID: "1, 2"}}
		return out
	}
	req, _ := BuildAISRequest(ir8aDataset(), AISContact{Name: "J", Phone: "91234567", Email: "a@b.sg"}, "A", "B", true, false)
	res, err := c.Submit(context.Background(), "tok-x", req)
	if err != nil || res.OK() || !strings.Contains(res.Summary(), "IR8A.PeriodPaymentFromDate [record 1, 2]: This field cannot be blank.") {
		t.Fatalf("summary %v %+v", err, res)
	}
}

// TestCorppassFlow runs validate → approve → Corppass sign-in → submit against
// a fake APEX, through the HTTP handlers and a real database.
func TestCorppassFlow(t *testing.T) {
	dsn := os.Getenv("HALAOS_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("HALAOS_TEST_DATABASE_URL not set")
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	q := store.New(pool)
	ais, fake := newTestAIS(t, "production")
	svc := NewService(q, pool, slog.New(slog.NewTextHandler(io.Discard, nil)), Config{FileDir: t.TempDir(), AIS: ais})
	h := NewHandler(svc, q, slog.New(slog.NewTextHandler(io.Discard, nil)))
	h.SetAppURL("https://people.example.com/")

	sfx := fmt.Sprint(time.Now().UnixNano())
	var cid, uid, sid int64
	if err := pool.QueryRow(ctx, `INSERT INTO companies (name, country, uen) VALUES ($1, 'SGP', '201812345K') RETURNING id`, "AIS Co "+sfx).Scan(&cid); err != nil {
		t.Fatal(err)
	}
	defer pool.Exec(ctx, `DELETE FROM companies WHERE id = $1`, cid) //nolint:errcheck
	if err := pool.QueryRow(ctx, `INSERT INTO users (company_id, email, password_hash, first_name, last_name, role) VALUES ($1, $2, 'x', 'Jane', 'Lim', 'admin') RETURNING id`, cid, "ais"+sfx+"@t.test").Scan(&uid); err != nil {
		t.Fatal(err)
	}
	defer pool.Exec(ctx, `DELETE FROM users WHERE id = $1`, uid) //nolint:errcheck
	data, _ := json.Marshal(ir8aDataset())
	if err := pool.QueryRow(ctx, `INSERT INTO gov_submissions (company_id, agency, form_code, period, channel, status, data, preflight)
		VALUES ($1, 'IRAS', 'iras_ir8a', '2026', 'corppass_api', 'ready', $2, '{"blocking":false}') RETURNING id`, cid, data).Scan(&sid); err != nil {
		t.Fatal(err)
	}
	defer pool.Exec(ctx, `DELETE FROM gov_submissions WHERE id = $1`, sid) //nolint:errcheck

	gin.SetMode(gin.TestMode)
	r := gin.New()
	prot := r.Group("/api")
	prot.Use(func(c *gin.Context) {
		c.Set(auth.ContextKeyCompanyID, cid)
		c.Set(auth.ContextKeyUserID, uid)
		c.Set(auth.ContextKeyRole, auth.RoleAdmin)
	})
	h.RegisterRoutes(prot)
	h.RegisterPublic(r.Group("/v1"), func(c *gin.Context) { c.Next() })
	call := func(method, path string, body any) *httptest.ResponseRecorder {
		var rd io.Reader
		if body != nil {
			b, _ := json.Marshal(body)
			rd = bytes.NewReader(b)
		}
		w := httptest.NewRecorder()
		req := httptest.NewRequest(method, path, rd)
		req.Header.Set("Content-Type", "application/json")
		r.ServeHTTP(w, req)
		return w
	}
	start := func(validate bool) string {
		w := call("POST", fmt.Sprintf("/api/gov/submissions/%d/corppass", sid), map[string]any{
			"name": "Jane Lim", "phone": "91234567", "email": "jane@example.sg", "validate_only": validate})
		var out struct {
			Data struct {
				AuthorizeURL string `json:"authorize_url"`
			} `json:"data"`
		}
		_ = json.Unmarshal(w.Body.Bytes(), &out)
		if w.Code != 200 || out.Data.AuthorizeURL == "" {
			t.Fatalf("start (validate=%v): %d %s", validate, w.Code, w.Body.String())
		}
		return out.Data.AuthorizeURL
	}
	callback := func(code, state string) url.Values {
		w := call("GET", "/v1/public/corppass/callback?"+url.Values{"code": {code}, "state": {state}}.Encode(), nil)
		if w.Code != http.StatusFound || !strings.HasPrefix(w.Header().Get("Location"), "https://people.example.com/gov-filings?") {
			t.Fatalf("callback: %d %s", w.Code, w.Header().Get("Location"))
		}
		u, _ := url.Parse(w.Header().Get("Location"))
		return u.Query()
	}
	status := func() (st string, ref *string) {
		if err := pool.QueryRow(ctx, `SELECT status, reference_no FROM gov_submissions WHERE id = $1`, sid).Scan(&st, &ref); err != nil {
			t.Fatal(err)
		}
		return
	}

	// Sending is refused before approval; validation is allowed.
	if w := call("POST", fmt.Sprintf("/api/gov/submissions/%d/corppass", sid), map[string]any{"name": "J", "phone": "9", "email": "a@b.sg"}); w.Code != http.StatusConflict {
		t.Fatalf("send before approval: %d %s", w.Code, w.Body.String())
	}
	code, state := fake.authorize(start(true))
	if res := callback(code, state); res.Get("corppass") != "ok" || !strings.Contains(res.Get("msg"), "Validation: IRAS accepted") {
		t.Fatalf("validate result %v", res)
	}
	if st, _ := status(); st != "ready" || !fake.payloads[0].OrgAndSubmissionInfo.ValidateOnly {
		t.Fatalf("after validation status %s", st)
	}
	// A state is single use.
	if res := callback(code, state); res.Get("corppass") != "error" || !strings.Contains(res.Get("msg"), "expired or was already used") {
		t.Fatalf("replay %v", res)
	}

	if w := call("POST", fmt.Sprintf("/api/gov/submissions/%d/approve", sid), nil); w.Code != 200 {
		t.Fatalf("approve: %d %s", w.Code, w.Body.String())
	}
	code, state = fake.authorize(start(false))
	res := callback(code, state)
	if res.Get("corppass") != "ok" || res.Get("submission") != fmt.Sprint(sid) {
		t.Fatalf("submit result %v", res)
	}
	st, ref := status()
	if st != "submitted" || ref == nil || *ref != "1500003994" {
		t.Fatalf("after submit: %s %v", st, ref)
	}
	last := fake.payloads[len(fake.payloads)-1].OrgAndSubmissionInfo
	if last.ValidateOnly || last.AuthorisedPersonName != "Jane Lim" || last.EmployerTaxRefNumber != "201812345K" || last.SoftwareCompanyName != "Acme Software Pte Ltd" {
		t.Fatalf("submitted org %+v", last)
	}
	if w := call("GET", "/v1/public/apex/jwks.json", nil); w.Code != 200 || !strings.Contains(w.Body.String(), `"kid":"key-1"`) {
		t.Fatalf("jwks %d %s", w.Code, w.Body.String())
	}
}
