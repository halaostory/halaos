package govfiling

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/halaostory/halaos/internal/store"
)

// Corppass-authorised API submissions (IRAS AIS-API 2.0).
//
// Flow: HR approves the submission → presses "Sign in with Corppass" →
// StartCorppass stores a single-use state + PKCE verifier and returns the
// Corppass authorize URL → the approver signs in → CorppassCallback trades
// the code for a 5-minute token and sends the records. "Validate with IRAS"
// runs the same flow with validateOnly=true and files nothing.

// CorppassStartInput is the authorised person's declaration.
type CorppassStartInput struct {
	Name         string `json:"name"`
	Phone        string `json:"phone"`
	Email        string `json:"email"`
	ValidateOnly bool   `json:"validate_only"`
	Amendment    bool   `json:"amendment"`
}

type corppassParams struct {
	Contact      AISContact `json:"contact"`
	ValidateOnly bool       `json:"validate_only"`
	Amendment    bool       `json:"amendment"`
}

// AISStatus describes the server's IRAS API configuration for the UI.
func (s *Service) AISStatus() map[string]any {
	if s.ais == nil {
		return map[string]any{"configured": false}
	}
	return map[string]any{"configured": true, "env": s.ais.Env()}
}

// AISJWKS is the public key set for APEX (nil when not configured).
func (s *Service) AISJWKS() map[string]any {
	if s.ais == nil {
		return nil
	}
	return s.ais.JWKS()
}

func hashState(st string) string {
	sum := sha256.Sum256([]byte(st))
	return hex.EncodeToString(sum[:])
}

func (s *Service) aisRequest(sub *store.GovSubmission, p corppassParams) (*AISRequest, []string) {
	var ds Dataset
	_ = json.Unmarshal(sub.Data, &ds)
	return BuildAISRequest(ds, p.Contact, s.ais.cfg.SoftwareCompany, s.ais.cfg.SoftwareName, p.ValidateOnly, p.Amendment)
}

// StartCorppass returns the Corppass sign-in URL for one submission.
func (s *Service) StartCorppass(ctx context.Context, companyID, userID, id int64, in CorppassStartInput) (string, error) {
	if s.ais == nil {
		return "", invalid("the IRAS API is not configured on this server")
	}
	sub, err := s.get(ctx, companyID, id)
	if err != nil {
		return "", err
	}
	if sub.Channel != string(ChannelCorppass) {
		return "", invalid("this return is not set up for API submission — prepare it again with the Corppass API channel")
	}
	var pf Preflight
	_ = json.Unmarshal(sub.Preflight, &pf)
	if pf.Blocking {
		return "", invalid("resolve the blocking pre-flight issues and prepare the return again first")
	}
	switch {
	case in.ValidateOnly && (sub.Status == "ready" || sub.Status == "approved" || sub.Status == "failed"):
	case !in.ValidateOnly && sub.Status == "approved":
	default:
		if in.ValidateOnly {
			return "", fmt.Errorf("%w: submission is %s", ErrConflict, sub.Status)
		}
		return "", fmt.Errorf("%w: approve the return before sending it (status is %s)", ErrConflict, sub.Status)
	}
	p := corppassParams{Contact: AISContact{Name: in.Name, Phone: in.Phone, Email: in.Email}, ValidateOnly: in.ValidateOnly, Amendment: in.Amendment}
	if _, problems := s.aisRequest(sub, p); len(problems) > 0 {
		return "", invalid("fix before sending to IRAS: %s", strings.Join(problems, "; "))
	}
	raw := make([]byte, 32)
	_, _ = rand.Read(raw)
	state := base64.RawURLEncoding.EncodeToString(raw)
	verifier, challenge := NewPKCE()
	pj, _ := json.Marshal(p)
	if err := s.q.CreateGovOAuthState(ctx, store.CreateGovOAuthStateParams{
		StateHash: hashState(state), CompanyID: companyID, SubmissionID: id, UserID: userID,
		CodeVerifier: verifier, Params: pj, ExpiresAt: s.now().Add(10 * time.Minute),
	}); err != nil {
		return "", err
	}
	_ = s.q.PurgeGovOAuthStates(ctx)
	what := "submission"
	if in.ValidateOnly {
		what = "validation"
	}
	s.event(ctx, id, "log", "Corppass sign-in started for IRAS "+what+" ("+s.ais.Env()+")", nil, &userID)
	return s.ais.AuthorizeURL(state, challenge), nil
}

// CorppassResult is what the callback page shows.
type CorppassResult struct {
	SubmissionID int64  `json:"submission_id"`
	OK           bool   `json:"ok"`
	Message      string `json:"message"`
}

// CorppassCallback finishes the sign-in and sends (or validates) the records.
func (s *Service) CorppassCallback(ctx context.Context, state, code, oauthErr string) (*CorppassResult, error) {
	if s.ais == nil {
		return nil, invalid("the IRAS API is not configured on this server")
	}
	if state == "" {
		return nil, invalid("missing state")
	}
	st, err := s.q.ConsumeGovOAuthState(ctx, hashState(state))
	if err != nil {
		return nil, invalid("this Corppass sign-in link has expired or was already used — start again from HalaPeople")
	}
	res := &CorppassResult{SubmissionID: st.SubmissionID}
	actor := &st.UserID
	if oauthErr != "" || code == "" {
		res.Message = "Corppass sign-in was not completed (" + firstNonEmpty(oauthErr, "no code") + ")"
		s.event(ctx, st.SubmissionID, "log", res.Message, nil, actor)
		return res, nil
	}
	var p corppassParams
	_ = json.Unmarshal(st.Params, &p)
	sub, err := s.get(ctx, st.CompanyID, st.SubmissionID)
	if err != nil {
		return nil, err
	}
	if !p.ValidateOnly && sub.Status != "approved" {
		res.Message = "the return is " + sub.Status + " — nothing was sent"
		return res, nil
	}
	payload, problems := s.aisRequest(sub, p)
	if len(problems) > 0 {
		res.Message = "not sent: " + strings.Join(problems, "; ")
		return res, nil
	}
	token, err := s.ais.ExchangeCode(ctx, code, st.CodeVerifier)
	if err != nil {
		res.Message = err.Error()
		s.event(ctx, sub.ID, "log", res.Message, nil, actor)
		return res, nil
	}

	if p.ValidateOnly {
		out, err := s.ais.Submit(ctx, token, payload)
		if err != nil {
			res.Message = err.Error()
		} else {
			res.OK, res.Message = out.OK(), "Validation: "+out.Summary()
			s.event(ctx, sub.ID, "log", res.Message, out, actor)
			return res, nil
		}
		s.event(ctx, sub.ID, "log", "IRAS validation failed: "+res.Message, nil, actor)
		return res, nil
	}

	_ = s.q.SetGovSubmissionStatus(ctx, store.SetGovSubmissionStatusParams{ID: sub.ID, Status: "running"})
	s.event(ctx, sub.ID, "status", "sending to IRAS AIS-API ("+s.ais.Env()+")", map[string]any{"records": len(payload.EmployeePersonalParticulars)}, actor)
	out, err := s.ais.Submit(ctx, token, payload)
	if err != nil {
		// The request may or may not have reached IRAS.
		msg := err.Error() + " — check myTax Portal (View Employment Income Records) before retrying"
		_ = s.q.SetGovSubmissionStatus(context.Background(), store.SetGovSubmissionStatusParams{ID: sub.ID, Status: "failed", ErrorMessage: &msg})
		s.event(context.Background(), sub.ID, "status", "failed: "+msg, nil, actor)
		res.Message = msg
		return res, nil
	}
	summary := out.Summary()
	if !out.OK() {
		_ = s.q.SetGovSubmissionStatus(ctx, store.SetGovSubmissionStatusParams{ID: sub.ID, Status: "failed", ErrorMessage: &summary})
		s.event(ctx, sub.ID, "status", "failed: "+summary, out, actor)
		res.Message = summary
		return res, nil
	}
	if s.ais.Env() != "production" {
		// Sandbox: IRAS's test system answered; nothing was filed.
		_ = s.q.SetGovSubmissionStatus(ctx, store.SetGovSubmissionStatusParams{ID: sub.ID, Status: "approved"})
		res.OK, res.Message = true, "Sandbox: "+summary+" (acknowledgement "+out.Data.AcknowledgementCode+"). Nothing was filed with IRAS."
		s.event(ctx, sub.ID, "log", res.Message, out, actor)
		return res, nil
	}
	ref := out.Data.AcknowledgementCode
	if ref == "" {
		ref = "IRAS-AIS " + s.now().Format("2006-01-02 15:04")
	}
	outputs, _ := json.Marshal(map[string]string{"iras_return_code": out.ReturnCode, "iras_message": summary, "acknowledgement_code": out.Data.AcknowledgementCode})
	done, err := s.q.MarkGovSubmissionSubmitted(ctx, store.MarkGovSubmissionSubmittedParams{ID: sub.ID, ReferenceNo: &ref, Outputs: outputs})
	if err != nil {
		return nil, errors.Join(errors.New("IRAS accepted the records (acknowledgement "+ref+") but saving the result failed"), err)
	}
	s.afterSubmitted(ctx, done, actor)
	s.event(ctx, sub.ID, "status", "submitted — IRAS acknowledgement "+ref, out, actor)
	res.OK, res.Message = true, summary+" — acknowledgement "+ref+". IRAS also e-mails the acknowledgement."
	return res, nil
}

func firstNonEmpty(v ...string) string {
	for _, s := range v {
		if s != "" {
			return s
		}
	}
	return ""
}
