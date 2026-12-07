package browser

import (
	"context"
	"errors"
	"fmt"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/chromedp/cdproto/network"
	"github.com/chromedp/chromedp"
)

// Hooks connect a run to the outside world (log, evidence store, human handoff).
type Hooks interface {
	// Log records progress. Secret values are never passed here.
	Log(step int, action Action, msg string)
	// Evidence stores a screenshot and returns a reference to it.
	Evidence(name string, png []byte) (string, error)
	// AskHuman blocks until a human answers prompt (e.g. CAPTCHA text, OTP)
	// or ctx expires. The screenshot shows the human what the browser sees.
	AskHuman(ctx context.Context, name, prompt string, screenshot []byte) (string, error)
}

// LiveHuman is optionally implemented by Hooks for human_action steps: it
// shows the person a screenshot that refresh() keeps current, and returns
// when done() reports the page reached the expected state, when the person
// says they are done, or with an error when ctx expires.
type LiveHuman interface {
	WaitHuman(ctx context.Context, name, prompt string, refresh func() []byte, done func() bool) error
}

// ConfirmAnswer is what a person answers to let the final step run.
const ConfirmAnswer = "confirm"

// Guard is optionally implemented by Hooks: it is consulted before every
// step (and therefore before the final submit) so a run can be aborted, e.g.
// when the submission was cancelled while the browser was waiting.
type Guard interface {
	BeforeStep(ctx context.Context, step int, s Step) error
}

// Result is what a successful run produced.
type Result struct {
	Outputs  map[string]string `json:"outputs"`
	Evidence []string          `json:"evidence"`
	// StoppedBeforeFinal is true for dry runs: everything up to the submit
	// step ran, nothing was filed.
	StoppedBeforeFinal bool `json:"stopped_before_final"`
}

// Options tune a single run.
type Options struct {
	DryRun bool // stop before the step marked Final
}

// ErrMissingOutput means the portal did not show what proves submission
// (e.g. a reference number), so the run must not be marked submitted.
var ErrMissingOutput = errors.New("required output not found")

// Runner executes playbooks in a headless Chromium.
type Runner struct {
	ExecPath    string        // Chrome/Chromium binary; empty = autodetect
	Headless    bool          // true in production
	StepTimeout time.Duration // default per-step timeout
	HumanWait   time.Duration // how long to wait for a human answer
}

// NewRunner returns a runner with sensible defaults. CHROME_PATH overrides
// the browser binary.
func NewRunner() *Runner {
	return &Runner{
		ExecPath:    os.Getenv("CHROME_PATH"),
		Headless:    true,
		StepTimeout: 30 * time.Second,
		HumanWait:   15 * time.Minute,
	}
}

// Run executes the playbook. The caller's ctx bounds the whole run.
func (r *Runner) Run(ctx context.Context, pb Playbook, vars Vars, hooks Hooks, opt Options) (*Result, error) {
	if err := pb.Validate(); err != nil {
		return nil, err
	}
	opts := append(chromedp.DefaultExecAllocatorOptions[:],
		chromedp.Flag("headless", r.Headless),
		chromedp.NoSandbox,
		chromedp.Flag("disable-dev-shm-usage", true),
		chromedp.WindowSize(1366, 900),
	)
	if r.ExecPath != "" {
		opts = append(opts, chromedp.ExecPath(r.ExecPath))
	}
	allocCtx, cancelAlloc := chromedp.NewExecAllocator(ctx, opts...)
	defer cancelAlloc()
	bctx, cancel := chromedp.NewContext(allocCtx)
	defer cancel()
	if err := chromedp.Run(bctx, network.Enable()); err != nil {
		return nil, fmt.Errorf("start browser: %w", err)
	}

	if vars.Input == nil {
		vars.Input = map[string]string{}
	}
	res := &Result{Outputs: map[string]string{}}
	snap := func(name string) []byte {
		var buf []byte
		// The page may still be navigating after a click: wait until the
		// document is ready, and retry a couple of times.
		for attempt := 0; attempt < 3 && len(buf) == 0; attempt++ {
			sctx, c := context.WithTimeout(bctx, 10*time.Second)
			_ = chromedp.Run(sctx, chromedp.WaitReady("body", chromedp.ByQuery))
			if err := chromedp.Run(sctx, chromedp.FullScreenshot(&buf, 80)); err != nil {
				buf = nil
			}
			c()
		}
		if len(buf) == 0 {
			return nil
		}
		if name != "" && hooks != nil {
			if ref, err := hooks.Evidence(name, buf); err == nil && ref != "" {
				res.Evidence = append(res.Evidence, ref)
			}
		}
		return buf
	}

	if pb.StartURL != "" {
		if err := r.do(bctx, chromedp.Navigate(pb.StartURL)); err != nil {
			snap("error-start")
			return res, fmt.Errorf("open %s: %w", pb.StartURL, err)
		}
	}

	for i, s := range pb.Steps {
		if g, ok := hooks.(Guard); ok {
			if err := g.BeforeStep(ctx, i, s); err != nil {
				return res, fmt.Errorf("stopped before step %d: %w", i, err)
			}
		}
		if s.Final && opt.DryRun {
			snap("dry-run-before-submit")
			log(hooks, i, s.Action, "dry run: stopped before final submit step")
			res.StoppedBeforeFinal = true
			return res, nil
		}
		if s.Final && pb.ConfirmFinal {
			if hooks == nil {
				return res, errors.New("confirmation required but no handler configured")
			}
			png := snap("before-submit")
			log(hooks, i, s.Action, "waiting for a person to confirm the submission")
			hctx, hcancel := context.WithTimeout(ctx, r.HumanWait)
			ans, err := hooks.AskHuman(hctx, "confirm_submit", "Check the figures on screen. Confirm to submit, or stop the run.", png)
			hcancel()
			if err != nil {
				return res, fmt.Errorf("confirmation: %w", err)
			}
			if !strings.EqualFold(strings.TrimSpace(ans), ConfirmAnswer) {
				return res, errors.New("the submission was not confirmed — nothing was submitted")
			}
			log(hooks, i, s.Action, "submission confirmed by a person")
		}
		if s.Action == ActForEachLine {
			if err := r.forEach(bctx, i, s, &vars, res, hooks, snap); err != nil {
				return res, err
			}
			continue
		}
		if err := r.step(bctx, i, s, &vars, res, hooks, snap); err != nil {
			if s.Optional {
				log(hooks, i, s.Action, "optional step skipped: "+err.Error())
				continue
			}
			snap(fmt.Sprintf("error-step-%02d", i))
			r.pageHints(bctx, i, s.Action, hooks)
			return res, fmt.Errorf("step %d (%s): %w", i, s.Action, err)
		}
	}
	for _, k := range pb.RequiredOutputs {
		if strings.TrimSpace(res.Outputs[k]) == "" {
			snap("error-missing-output")
			return res, fmt.Errorf("%w: %s", ErrMissingOutput, k)
		}
	}
	return res, nil
}

// forEach runs a for_each_line block once per line.
func (r *Runner) forEach(ctx context.Context, i int, s Step, vars *Vars, res *Result, hooks Hooks, snap func(string) []byte) error {
	log(hooks, i, s.Action, fmt.Sprintf("%d lines", len(vars.Lines)))
	defer func() { vars.Line = nil }()
	for n, line := range vars.Lines {
		vars.Line = line
		for j, sub := range s.Steps {
			if err := r.step(ctx, i, sub, vars, res, hooks, snap); err != nil {
				if sub.Optional {
					log(hooks, i, sub.Action, "optional step skipped: "+err.Error())
					continue
				}
				snap(fmt.Sprintf("error-step-%02d-line-%d", i, n+1))
				r.pageHints(ctx, i, sub.Action, hooks)
				return fmt.Errorf("step %d.%d (%s) for line %d (%s): %w", i, j, sub.Action, n+1, line["employee_no"], err)
			}
		}
	}
	return nil
}

// pageHints logs the visible form fields, buttons and links with a selector
// for each, so whoever records a playbook can fix a step that did not match.
func (r *Runner) pageHints(ctx context.Context, i int, a Action, hooks Hooks) {
	if hooks == nil {
		return
	}
	var hints []string
	hctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if err := chromedp.Run(hctx, chromedp.Evaluate(pageHintsJS, &hints)); err != nil || len(hints) == 0 {
		return
	}
	log(hooks, i, a, "elements on the page (for fixing the playbook):\n"+strings.Join(hints, "\n"))
}

const pageHintsJS = `(() => {
  const out = [];
  const esc = (v) => (window.CSS && CSS.escape) ? CSS.escape(v) : v;
  for (const el of document.querySelectorAll('input, select, textarea, button, a[href], [role=button]')) {
    if (out.length >= 40) break;
    const r = el.getBoundingClientRect();
    if (r.width === 0 || r.height === 0) continue;
    if (el.type === 'hidden') continue;
    const tag = el.tagName.toLowerCase();
    let sel = '';
    if (el.id) sel = '#' + esc(el.id);
    else if (el.name) sel = tag + '[name="' + el.name + '"]';
    else if (el.getAttribute('aria-label')) sel = tag + '[aria-label="' + el.getAttribute('aria-label') + '"]';
    else if (el.getAttribute('data-testid')) sel = '[data-testid="' + el.getAttribute('data-testid') + '"]';
    else sel = tag + (el.className && typeof el.className === 'string' ? '.' + el.className.trim().split(/\s+/).slice(0, 2).map(esc).join('.') : '');
    const label = (el.innerText || el.value && el.type !== 'password' && el.value || el.placeholder || el.getAttribute('aria-label') || '').trim().replace(/\s+/g, ' ').slice(0, 60);
    out.push(sel + (el.type ? ' [' + el.type + ']' : '') + (label ? ' "' + label + '"' : ''));
  }
  return out;
})()`

func (r *Runner) do(ctx context.Context, actions ...chromedp.Action) error {
	tctx, cancel := context.WithTimeout(ctx, r.StepTimeout)
	defer cancel()
	return chromedp.Run(tctx, actions...)
}

func log(h Hooks, i int, a Action, msg string) {
	if h != nil {
		h.Log(i, a, msg)
	}
}

func (r *Runner) step(ctx context.Context, i int, s Step, vars *Vars, res *Result, hooks Hooks, snap func(string) []byte) error {
	sel, err := render(s.Selector, *vars)
	if err != nil {
		return err
	}
	val, err := render(s.Value, *vars)
	if err != nil {
		return err
	}
	shown := val
	if s.Secret || sensitiveTemplate(s.Value) {
		shown = "••••"
	}
	timeout := s.Timeout
	if timeout == 0 {
		timeout = r.StepTimeout
	}
	tctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	switch s.Action {
	case ActGoto:
		log(hooks, i, s.Action, val)
		return chromedp.Run(tctx, chromedp.Navigate(val))
	case ActFill:
		log(hooks, i, s.Action, fmt.Sprintf("%s = %s", sel, shown))
		return chromedp.Run(tctx,
			chromedp.WaitVisible(sel, chromedp.ByQuery),
			chromedp.Clear(sel, chromedp.ByQuery),
			chromedp.SendKeys(sel, val, chromedp.ByQuery),
		)
	case ActClick:
		log(hooks, i, s.Action, sel)
		if err := chromedp.Run(tctx, chromedp.WaitVisible(sel, chromedp.ByQuery), chromedp.Click(sel, chromedp.ByQuery)); err != nil {
			return err
		}
		// A click often starts a navigation: let it begin and the new
		// document load before the next step looks at the page.
		select {
		case <-time.After(400 * time.Millisecond):
		case <-ctx.Done():
			return ctx.Err()
		}
		return chromedp.Run(tctx, chromedp.WaitReady("body", chromedp.ByQuery))
	case ActSelect:
		log(hooks, i, s.Action, fmt.Sprintf("%s = %s", sel, shown))
		return chromedp.Run(tctx, chromedp.SetValue(sel, val, chromedp.ByQuery))
	case ActUpload:
		if vars.File == "" {
			return errors.New("no prepared file to upload")
		}
		log(hooks, i, s.Action, fmt.Sprintf("%s ← %s", sel, vars.File))
		return chromedp.Run(tctx, chromedp.SetUploadFiles(sel, []string{vars.File}, chromedp.ByQuery))
	case ActWaitVisible:
		log(hooks, i, s.Action, sel)
		return chromedp.Run(tctx, chromedp.WaitVisible(sel, chromedp.ByQuery))
	case ActAssertText:
		var body string
		if err := chromedp.Run(tctx, chromedp.Text("body", &body, chromedp.ByQuery)); err != nil {
			return err
		}
		if !strings.Contains(body, val) {
			return fmt.Errorf("page does not contain %q", val)
		}
		log(hooks, i, s.Action, "found "+val)
		return nil
	case ActExtract:
		var txt string
		if err := chromedp.Run(tctx, chromedp.WaitVisible(sel, chromedp.ByQuery), chromedp.Text(sel, &txt, chromedp.ByQuery)); err != nil {
			return err
		}
		txt = strings.TrimSpace(txt)
		if s.Pattern != "" {
			m := regexp.MustCompile(s.Pattern).FindStringSubmatch(txt)
			if m == nil {
				return fmt.Errorf("pattern %q not found in %q", s.Pattern, txt)
			}
			txt = m[len(m)-1]
		}
		res.Outputs[s.Name] = txt
		log(hooks, i, s.Action, fmt.Sprintf("%s = %s", s.Name, txt))
		return nil
	case ActScreenshot:
		snap(s.Name)
		log(hooks, i, s.Action, s.Name)
		return nil
	case ActSleep:
		d, err := time.ParseDuration(val)
		if err != nil {
			return err
		}
		select {
		case <-time.After(d):
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	case ActHumanInput:
		if hooks == nil {
			return errors.New("human input required but no handler configured")
		}
		png := snap("")
		log(hooks, i, s.Action, "waiting for human: "+s.Prompt)
		hctx, hcancel := context.WithTimeout(ctx, r.HumanWait)
		defer hcancel()
		ans, err := hooks.AskHuman(hctx, s.Name, s.Prompt, png)
		if err != nil {
			return fmt.Errorf("human input %q: %w", s.Name, err)
		}
		vars.Input[s.Name] = ans
		log(hooks, i, s.Action, "human answered "+s.Name)
		return nil
	case ActHumanAction:
		if hooks == nil {
			return errors.New("human action required but no handler configured")
		}
		hctx, hcancel := context.WithTimeout(ctx, r.HumanWait)
		defer hcancel()
		done := func() bool {
			if sel == "" {
				return false
			}
			var ok bool
			cctx, c := context.WithTimeout(ctx, 2*time.Second)
			defer c()
			_ = chromedp.Run(cctx, chromedp.Evaluate(fmt.Sprintf(`(() => { const e = document.querySelector(%q); return !!e && e.getBoundingClientRect().height > 0 })()`, sel), &ok))
			return ok
		}
		log(hooks, i, s.Action, "waiting for a person: "+s.Prompt)
		if lh, ok := hooks.(LiveHuman); ok {
			if err := lh.WaitHuman(hctx, s.Name, s.Prompt, func() []byte { return snap("") }, done); err != nil {
				return fmt.Errorf("human action %q: %w", s.Name, err)
			}
		} else if _, err := hooks.AskHuman(hctx, s.Name, s.Prompt, snap("")); err != nil {
			return fmt.Errorf("human action %q: %w", s.Name, err)
		}
		if sel != "" {
			// Whoever pressed Done, the page must now show the expected state.
			vctx, vc := context.WithTimeout(ctx, timeout)
			defer vc()
			if err := chromedp.Run(vctx, chromedp.WaitVisible(sel, chromedp.ByQuery)); err != nil {
				return fmt.Errorf("after %q the page does not show %s: %w", s.Name, sel, err)
			}
		}
		log(hooks, i, s.Action, s.Name+" done")
		return nil
	}
	return fmt.Errorf("unknown action %q", s.Action)
}

// sensitiveTemplate reports whether a step value is filled from a human
// answer (OTP, CAPTCHA) or a credential other than the username; such values
// are masked in the run log.
func sensitiveTemplate(v string) bool {
	if strings.Contains(v, ".Input.") {
		return true
	}
	return strings.Contains(v, ".Creds.") && strings.TrimSpace(v) != "{{.Creds.username}}"
}
