package browser

import (
	"context"
	"errors"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/halaostory/halaos/internal/govfiling/mockportal"
)

type fakeHooks struct {
	mu       sync.Mutex
	logs     []string
	evidence []string
	answers  map[string]string
	asked    []string
}

func (f *fakeHooks) Log(i int, a Action, msg string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.logs = append(f.logs, string(a)+": "+msg)
}
func (f *fakeHooks) Evidence(name string, png []byte) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(png) == 0 {
		return "", errors.New("empty screenshot")
	}
	f.evidence = append(f.evidence, name)
	return name, nil
}
func (f *fakeHooks) AskHuman(ctx context.Context, name, prompt string, png []byte) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.asked = append(f.asked, name)
	if len(png) == 0 {
		return "", errors.New("human must be shown a screenshot")
	}
	a, ok := f.answers[name]
	if !ok {
		return "", context.DeadlineExceeded
	}
	return a, nil
}

func chromePath(t *testing.T) string {
	for _, p := range []string{os.Getenv("CHROME_PATH"), "/opt/pw-browsers/chromium-1243/chrome-linux64/chrome", "/usr/bin/chromium", "/usr/bin/google-chrome"} {
		if p == "" {
			continue
		}
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	t.Skip("no Chrome/Chromium available")
	return ""
}

func mockPlaybook(base string) Playbook {
	return Playbook{
		ID: "mock.return", Agency: "MOCK", Portal: "Mock eFiling", StartURL: base + "/",
		RequiredOutputs: []string{"reference_no"},
		Steps: []Step{
			{Action: ActFill, Selector: "#username", Value: "{{.Creds.username}}"},
			{Action: ActFill, Selector: "#password", Value: "{{.Creds.password}}"},
			{Action: ActHumanInput, Name: "captcha", Prompt: "Type the CAPTCHA characters"},
			{Action: ActFill, Selector: "#captcha", Value: "{{.Input.captcha}}"},
			{Action: ActClick, Selector: "#login-btn"},
			{Action: ActHumanInput, Name: "otp", Prompt: "Enter the OTP sent to the registered mobile"},
			{Action: ActFill, Selector: "#otp", Value: "{{.Input.otp}}"},
			{Action: ActClick, Selector: "#otp-btn"},
			{Action: ActSelect, Selector: "#period", Value: "{{.Data.period}}"},
			{Action: ActUpload, Selector: "#file"},
			{Action: ActClick, Selector: "#submit-btn", Final: true},
			{Action: ActExtract, Selector: "#confirmation", Name: "reference_no", Pattern: `Reference No:\s*(\S+)`},
			{Action: ActScreenshot, Name: "confirmation"},
		},
	}
}

func TestRunner_MockPortalEndToEnd(t *testing.T) {
	exe := chromePath(t)
	portal := mockportal.New()
	srv := httptest.NewServer(portal.Handler())
	defer srv.Close()

	file := filepath.Join(t.TempDir(), "1601C_2026-10.dat")
	if err := os.WriteFile(file, []byte("H1601C,123456789000,2026-10\nD,...\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	r := NewRunner()
	r.ExecPath = exe
	r.StepTimeout = 15 * time.Second
	hooks := &fakeHooks{answers: map[string]string{"captcha": mockportal.Captcha, "otp": mockportal.OTP}}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()

	res, err := r.Run(ctx, mockPlaybook(srv.URL), Vars{
		Creds: map[string]string{"username": mockportal.Username, "password": mockportal.Password},
		Data:  map[string]string{"period": "2026-10"},
		File:  file,
	}, hooks, Options{})
	if err != nil {
		t.Fatalf("run failed: %v\nlogs:\n%s", err, strings.Join(hooks.logs, "\n"))
	}
	if res.Outputs["reference_no"] != "MOCK-000001" {
		t.Errorf("reference = %q", res.Outputs["reference_no"])
	}
	if len(portal.Received) != 1 || portal.Received[0].Period != "2026-10" || portal.Received[0].Filename != "1601C_2026-10.dat" {
		t.Errorf("portal received %+v", portal.Received)
	}
	if strings.Join(hooks.asked, ",") != "captcha,otp" {
		t.Errorf("human was asked %v", hooks.asked)
	}
	for _, l := range hooks.logs {
		for _, secret := range []string{mockportal.Password, mockportal.OTP} {
			if strings.Contains(l, secret) {
				t.Errorf("secret leaked into log: %s", l)
			}
		}
	}
	if len(res.Evidence) == 0 {
		t.Error("expected confirmation screenshot evidence")
	}
}

func TestRunner_NoHumanAnswerFailsSafely(t *testing.T) {
	exe := chromePath(t)
	portal := mockportal.New()
	srv := httptest.NewServer(portal.Handler())
	defer srv.Close()
	r := NewRunner()
	r.ExecPath = exe
	r.HumanWait = 2 * time.Second
	hooks := &fakeHooks{answers: map[string]string{}}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	_, err := r.Run(ctx, mockPlaybook(srv.URL), Vars{
		Creds: map[string]string{"username": mockportal.Username, "password": mockportal.Password},
		Data:  map[string]string{"period": "2026-10"}, File: "/nonexistent",
	}, hooks, Options{})
	if err == nil {
		t.Fatal("expected failure when nobody answers the CAPTCHA")
	}
	if len(portal.Received) != 0 {
		t.Error("nothing must be submitted")
	}
}

func TestRunner_WrongCaptchaDoesNotProduceReference(t *testing.T) {
	exe := chromePath(t)
	portal := mockportal.New()
	srv := httptest.NewServer(portal.Handler())
	defer srv.Close()
	r := NewRunner()
	r.ExecPath = exe
	r.StepTimeout = 5 * time.Second
	hooks := &fakeHooks{answers: map[string]string{"captcha": "WRONG", "otp": mockportal.OTP}}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	_, err := r.Run(ctx, mockPlaybook(srv.URL), Vars{
		Creds: map[string]string{"username": mockportal.Username, "password": mockportal.Password},
		Data:  map[string]string{"period": "2026-10"}, File: "/tmp/x",
	}, hooks, Options{})
	if err == nil {
		t.Fatal("expected failure on wrong captcha")
	}
}

func TestPlaybookValidate(t *testing.T) {
	bad := []Playbook{
		{ID: "x"},
		{ID: "x", Steps: []Step{{Action: "teleport"}}},
		{ID: "x", Steps: []Step{{Action: ActFill}}},
		{ID: "x", Steps: []Step{{Action: ActExtract, Selector: "#a"}}},
		{ID: "x", Steps: []Step{{Action: ActHumanInput, Name: "otp"}}},
		{ID: "x", Steps: []Step{{Action: ActExtract, Selector: "#a", Name: "n", Pattern: "("}}},
		{ID: "x", Steps: []Step{{Action: ActClick, Selector: "#a"}}}, // no final step
	}
	for i, p := range bad {
		if p.Validate() == nil {
			t.Errorf("case %d should be invalid", i)
		}
	}
	if err := mockPlaybook("http://x").Validate(); err != nil {
		t.Errorf("mock playbook invalid: %v", err)
	}
}

func TestRenderMissingKeyFails(t *testing.T) {
	if _, err := render("{{.Creds.username}}", Vars{Creds: map[string]string{}}); err == nil {
		t.Error("missing credential must fail instead of typing an empty string")
	}
}

func TestRunner_DryRunStopsBeforeSubmit(t *testing.T) {
	exe := chromePath(t)
	portal := mockportal.New()
	srv := httptest.NewServer(portal.Handler())
	defer srv.Close()
	file := filepath.Join(t.TempDir(), "r.dat")
	_ = os.WriteFile(file, []byte("x"), 0o600)
	r := NewRunner()
	r.ExecPath = exe
	hooks := &fakeHooks{answers: map[string]string{"captcha": mockportal.Captcha, "otp": mockportal.OTP}}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	res, err := r.Run(ctx, mockPlaybook(srv.URL), Vars{
		Creds: map[string]string{"username": mockportal.Username, "password": mockportal.Password},
		Data:  map[string]string{"period": "2026-10"}, File: file,
	}, hooks, Options{DryRun: true})
	if err != nil {
		t.Fatalf("dry run failed: %v", err)
	}
	if !res.StoppedBeforeFinal || len(portal.Received) != 0 {
		t.Fatalf("dry run must not submit: stopped=%v received=%d", res.StoppedBeforeFinal, len(portal.Received))
	}
}

type cancelHooks struct {
	fakeHooks
	cancelAt int
}

func (c *cancelHooks) BeforeStep(ctx context.Context, i int, s Step) error {
	if i >= c.cancelAt {
		return errors.New("cancelled by user")
	}
	return nil
}

func TestRunner_GuardStopsBeforeSubmit(t *testing.T) {
	exe := chromePath(t)
	portal := mockportal.New()
	srv := httptest.NewServer(portal.Handler())
	defer srv.Close()
	file := filepath.Join(t.TempDir(), "r.dat")
	_ = os.WriteFile(file, []byte("x"), 0o600)
	r := NewRunner()
	r.ExecPath = exe
	pb := mockPlaybook(srv.URL)
	final := 0
	for i, s := range pb.Steps {
		if s.Final {
			final = i
		}
	}
	hooks := &cancelHooks{fakeHooks: fakeHooks{answers: map[string]string{"captcha": mockportal.Captcha, "otp": mockportal.OTP}}, cancelAt: final}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	_, err := r.Run(ctx, pb, Vars{Creds: map[string]string{"username": mockportal.Username, "password": mockportal.Password},
		Data: map[string]string{"period": "2026-10"}, File: file}, hooks, Options{})
	if err == nil || !strings.Contains(err.Error(), "cancelled") {
		t.Fatalf("expected cancellation, got %v", err)
	}
	if len(portal.Received) != 0 {
		t.Fatal("a cancelled run must never submit")
	}
}

// liveHooks approves the QR "on the phone" once the person has been shown it.
type liveHooks struct {
	fakeHooks
	portal *mockportal.Portal
	shots  int
}

func (l *liveHooks) WaitHuman(ctx context.Context, name, prompt string, refresh func() []byte, done func() bool) error {
	if len(refresh()) == 0 {
		return errors.New("the person must see the screen")
	}
	l.shots++
	l.portal.ApproveQR()
	for {
		if done() {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(200 * time.Millisecond):
			refresh()
			l.shots++
		}
	}
}

func cpfPlaybook(base string) Playbook {
	return Playbook{
		ID: "mock.cpf", Agency: "CPF", Portal: "mock", StartURL: base + "/cpf/", ConfirmFinal: true,
		RequiredOutputs: []string{"reference_no"},
		Steps: []Step{
			{Action: ActHumanAction, Name: "singpass_qr", Prompt: "Scan the QR code with the Singpass app", Selector: "#dashboard"},
			{Action: ActForEachLine, Steps: []Step{
				{Action: ActSelect, Selector: "#month", Value: "{{.Data.period}}"},
				{Action: ActFill, Selector: "#nric", Value: "{{.Line.member_id}}"},
				{Action: ActFill, Selector: "#ow", Value: "{{.Line.ordinary_wages}}"},
				{Action: ActFill, Selector: "#aw", Value: "{{.Line.additional_wages}}"},
				{Action: ActClick, Selector: "#add-line"},
				{Action: ActWaitVisible, Selector: "#dashboard"},
			}},
			{Action: ActClick, Selector: "#review-btn"},
			{Action: ActAssertText, Value: "{{.Data.lines}} employees"},
			{Action: ActClick, Selector: "#submit-btn", Final: true},
			{Action: ActExtract, Selector: "#submission-no", Name: "reference_no"},
		},
	}
}

func TestRunner_QRLoginLinesAndConfirm(t *testing.T) {
	exe := chromePath(t)
	portal := mockportal.New()
	srv := httptest.NewServer(portal.Handler())
	defer srv.Close()
	period := time.Now().Format("2006-01")
	vars := func() Vars {
		return Vars{Data: map[string]string{"period": period, "lines": "2"}, Lines: []map[string]string{
			{"member_id": "S1234567D", "employee_no": "E1", "ordinary_wages": "5000.00", "additional_wages": "0.00"},
			{"member_id": "G1234567X", "employee_no": "E2", "ordinary_wages": "3200.50", "additional_wages": "1000.00"},
		}}
	}
	run := func(confirm string) (*Result, *liveHooks, error) {
		r := NewRunner()
		r.ExecPath = exe
		r.StepTimeout = 10 * time.Second
		h := &liveHooks{fakeHooks: fakeHooks{answers: map[string]string{"confirm_submit": confirm}}, portal: portal}
		ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
		defer cancel()
		res, err := r.Run(ctx, cpfPlaybook(srv.URL), vars(), h, Options{})
		return res, h, err
	}

	// Not confirmed: nothing is submitted.
	if _, h, err := run("stop"); err == nil || !strings.Contains(err.Error(), "not confirmed") {
		t.Fatalf("want not confirmed, got %v\n%s", err, strings.Join(h.logs, "\n"))
	}
	if len(portal.CPF) != 0 {
		t.Fatal("an unconfirmed run must not submit")
	}

	res, h, err := run("CONFIRM")
	if err != nil {
		t.Fatalf("run: %v\n%s", err, strings.Join(h.logs, "\n"))
	}
	if res.Outputs["reference_no"] != "CPF00000001" || len(portal.CPF) != 1 {
		t.Fatalf("outputs %v, portal %+v", res.Outputs, portal.CPF)
	}
	got := portal.CPF[0]
	if got.Month != period || len(got.Lines) != 2 || got.Lines[1] != (mockportal.CPFLine{NRIC: "G1234567X", OW: "3200.50", AW: "1000.00"}) {
		t.Fatalf("portal received %+v", got)
	}
	if h.shots < 1 || strings.Join(h.asked, ",") != "confirm_submit" {
		t.Fatalf("shots %d asked %v", h.shots, h.asked)
	}
}

func TestRunner_PageHintsOnFailure(t *testing.T) {
	exe := chromePath(t)
	portal := mockportal.New()
	srv := httptest.NewServer(portal.Handler())
	defer srv.Close()
	r := NewRunner()
	r.ExecPath = exe
	r.StepTimeout = 2 * time.Second
	h := &fakeHooks{}
	pb := Playbook{ID: "x", StartURL: srv.URL + "/", Steps: []Step{
		{Action: ActClick, Selector: "#no-such-button"},
		{Action: ActClick, Selector: "#login-btn", Final: true},
	}}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if _, err := r.Run(ctx, pb, Vars{}, h, Options{}); err == nil {
		t.Fatal("expected failure")
	}
	logs := strings.Join(h.logs, "\n")
	for _, want := range []string{"#username [text]", "#login-btn [submit] \"Log in\""} {
		if !strings.Contains(logs, want) {
			t.Errorf("hints lack %q:\n%s", want, logs)
		}
	}
}

func TestPlaybookValidate_Blocks(t *testing.T) {
	bad := []Playbook{
		{ID: "x", Steps: []Step{{Action: ActForEachLine}, {Action: ActClick, Selector: "#a", Final: true}}},
		{ID: "x", Steps: []Step{{Action: ActForEachLine, Steps: []Step{{Action: ActClick, Selector: "#a", Final: true}}}}},
		{ID: "x", Steps: []Step{{Action: ActHumanAction, Name: "qr"}, {Action: ActClick, Selector: "#a", Final: true}}},
	}
	for i, p := range bad {
		if p.Validate() == nil {
			t.Errorf("case %d should be invalid", i)
		}
	}
	if err := cpfPlaybook("http://x").Validate(); err != nil {
		t.Errorf("cpf playbook invalid: %v", err)
	}
}
