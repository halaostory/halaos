package govfiling

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5"

	"github.com/halaostory/halaos/internal/govfiling/browser"
	"github.com/halaostory/halaos/internal/store"
	"github.com/halaostory/halaos/pkg/response"
)

// builtinPlaybooks are shipped with HalaOS. Real government portals are not
// included: their markup changes without notice and must be recorded and
// dry-run against the live site per company (see /gov/playbooks).
func builtinPlaybook(formCode string) (*browser.Playbook, bool) {
	if formCode != "mock_return" {
		return nil, false
	}
	base := strings.TrimRight(os.Getenv("GOV_MOCK_PORTAL_URL"), "/")
	if base == "" {
		return nil, false
	}
	return &browser.Playbook{
		ID: "mock.return", Agency: "MOCK", Portal: "mock", Title: "Mock eFiling portal", StartURL: base + "/",
		Verified: true, RequiredOutputs: []string{"reference_no"},
		Steps: []browser.Step{
			{Action: browser.ActFill, Selector: "#username", Value: "{{.Creds.username}}"},
			{Action: browser.ActFill, Selector: "#password", Value: "{{.Creds.password}}", Secret: true},
			{Action: browser.ActHumanInput, Name: "captcha", Prompt: "Type the characters shown in the CAPTCHA image"},
			{Action: browser.ActFill, Selector: "#captcha", Value: "{{.Input.captcha}}"},
			{Action: browser.ActClick, Selector: "#login-btn"},
			{Action: browser.ActHumanInput, Name: "otp", Prompt: "Enter the one-time PIN sent to the registered mobile number"},
			{Action: browser.ActFill, Selector: "#otp", Value: "{{.Input.otp}}"},
			{Action: browser.ActClick, Selector: "#otp-btn"},
			{Action: browser.ActSelect, Selector: "#period", Value: "{{.Data.period}}"},
			{Action: browser.ActUpload, Selector: "#file"},
			{Action: browser.ActScreenshot, Name: "before-submit"},
			{Action: browser.ActClick, Selector: "#submit-btn", Final: true},
			{Action: browser.ActExtract, Selector: "#confirmation", Name: "reference_no", Pattern: `Reference No:\s*(\S+)`},
			{Action: browser.ActScreenshot, Name: "confirmation"},
		},
	}, true
}

// resolvedPlaybook is a playbook plus where it came from.
type resolvedPlaybook struct {
	Playbook browser.Playbook
	Key      string
	Verified bool
}

func loadPlaybook(ctx context.Context, q *store.Queries, companyID int64, formCode string) (*resolvedPlaybook, error) {
	row, err := q.GetGovPlaybookForForm(ctx, store.GetGovPlaybookForFormParams{CompanyID: &companyID, FormCode: formCode})
	if err == nil {
		var pb browser.Playbook
		if err := json.Unmarshal(row.Definition, &pb); err != nil {
			return nil, fmt.Errorf("playbook %s: %w", row.PlaybookKey, err)
		}
		pb.Verified = row.Verified
		return &resolvedPlaybook{Playbook: pb, Key: row.PlaybookKey, Verified: row.Verified}, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return nil, err
	}
	if pb, ok := builtinPlaybook(formCode); ok {
		return &resolvedPlaybook{Playbook: *pb, Key: pb.ID, Verified: pb.Verified}, nil
	}
	return nil, nil
}

// TemplateNeedsRecording marks selectors a person must fill in during the
// recording walkthrough (see docs/singapore.md).
const TemplateNeedsRecording = "RECORD:"

// hasPlaceholders reports whether a playbook still has template selectors
// that were never recorded.
func hasPlaceholders(def []byte) bool {
	return strings.Contains(string(def), TemplateNeedsRecording)
}

// playbookTemplate returns a starting point for a company playbook. It is
// never run as-is: its selectors are placeholders until someone records them
// against the live portal, dry-runs it and marks it verified.
func playbookTemplate(formCode string) (*browser.Playbook, bool) {
	switch formCode {
	case "cpf_contribution":
		rec := func(what string) string { return TemplateNeedsRecording + " " + what }
		return &browser.Playbook{
			ID: "company.cpf_ezpay", Agency: "CPF", Portal: "cpf_ezpay",
			Title:    "CPF EZPay monthly contribution (Singpass QR login)",
			StartURL: "https://www.cpf.gov.sg/employer", ConfirmFinal: true,
			RequiredOutputs: []string{"reference_no"},
			Steps: []browser.Step{
				// No stored credentials: a person of the employer scans the
				// Singpass QR code shown in the run's live screenshot.
				{Action: browser.ActHumanAction, Name: "singpass_qr",
					Prompt:   "Open the Singpass app and scan the QR code on this screen (Corppass user with CPF EZPay access)",
					Selector: rec("element only shown after login, e.g. the EZPay dashboard")},
				{Action: browser.ActClick, Selector: rec("'Make CPF contribution' / submission menu")},
				{Action: browser.ActSelect, Selector: rec("contribution month"), Value: "{{.Data.period}}"},
				{Action: browser.ActForEachLine, Steps: []browser.Step{
					{Action: browser.ActClick, Selector: rec("'Add employee' button")},
					{Action: browser.ActFill, Selector: rec("NRIC/FIN field"), Value: "{{.Line.member_id}}"},
					{Action: browser.ActFill, Selector: rec("ordinary wages field"), Value: "{{.Line.ordinary_wages}}"},
					{Action: browser.ActFill, Selector: rec("additional wages field"), Value: "{{.Line.additional_wages}}"},
					{Action: browser.ActClick, Selector: rec("save line button")},
				}},
				{Action: browser.ActClick, Selector: rec("'Next' / review button")},
				{Action: browser.ActScreenshot, Name: "review"},
				{Action: browser.ActClick, Selector: rec("final 'Submit' button"), Final: true},
				{Action: browser.ActExtract, Selector: rec("submission number on the acknowledgement page"), Name: "reference_no"},
				{Action: browser.ActScreenshot, Name: "acknowledgement"},
			},
		}, true
	}
	return nil, false
}

// PlaybookTemplate serves the starting template for a form.
//
//	GET /gov/playbook-templates/:form_code
func (h *Handler) PlaybookTemplate(c *gin.Context) {
	pb, ok := playbookTemplate(c.Param("form_code"))
	if !ok {
		response.NotFound(c, "No template for this form")
		return
	}
	response.OK(c, pb)
}

func (r *resolvedPlaybook) recordingPending() bool {
	b, _ := json.Marshal(r.Playbook)
	return hasPlaceholders(b)
}
