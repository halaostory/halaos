// Package mockportal is a tiny fake government e-filing portal used in tests
// and local demos of the browser submission agent. It mimics the usual flow:
// login + CAPTCHA → OTP → upload return file → confirmation with reference no.
package mockportal

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"html"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"
)

const (
	Username = "employer01"
	Password = "s3cret!"
	Captcha  = "K7Q2P"
	OTP      = "246810"
)

// Portal is an in-memory fake portal.
type Portal struct {
	mu       sync.Mutex
	stage    map[string]string // session -> stage
	Received []Upload
	// CPF-style flow (/cpf/): QR login approved on the "phone", per-employee
	// wage entry, review, submit.
	qrApproved bool
	cpfLines   map[string][]CPFLine // session -> lines entered
	cpfMonth   map[string]string
	CPF        []CPFSubmission
}

// CPFLine is one employee entered on the CPF-style form.
type CPFLine struct{ NRIC, OW, AW string }

// CPFSubmission is a submitted CPF-style contribution.
type CPFSubmission struct {
	Month  string
	Lines  []CPFLine
	Number string
}

// ApproveQR simulates the employer scanning the login QR with their phone.
func (p *Portal) ApproveQR() {
	p.mu.Lock()
	p.qrApproved = true
	p.mu.Unlock()
}

// Upload is a file the portal accepted.
type Upload struct {
	Filename  string
	SHA256    string
	Reference string
	Period    string
}

// New creates a portal.
func New() *Portal {
	return &Portal{stage: map[string]string{}, cpfLines: map[string][]CPFLine{}, cpfMonth: map[string]string{}}
}

const page = `<!doctype html><html><head><title>Mock Gov eFiling</title></head><body><h1>Mock Government eFiling</h1>%s</body></html>`

func (p *Portal) session(w http.ResponseWriter, r *http.Request) string {
	if c, err := r.Cookie("sid"); err == nil {
		return c.Value
	}
	sid := fmt.Sprintf("s%d", len(p.stage)+1)
	http.SetCookie(w, &http.Cookie{Name: "sid", Value: sid, Path: "/"})
	return sid
}

// Handler returns the portal's HTTP handler.
func (p *Portal) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		p.mu.Lock()
		defer p.mu.Unlock()
		p.session(w, r)
		fmt.Fprintf(w, page, `<form method="post" action="/login">
<label>User ID <input id="username" name="username"></label>
<label>Password <input id="password" name="password" type="password"></label>
<div><span id="captcha-img" style="display:inline-block;padding:6px 14px;background:#ddd;font:italic bold 26px serif;letter-spacing:6px;text-decoration:line-through;transform:skewX(-12deg)">`+Captcha+`</span> <span id="captcha-hint">Type the characters shown</span></div>
<input id="captcha" name="captcha">
<button id="login-btn" type="submit">Log in</button></form>`)
	})
	mux.HandleFunc("/login", func(w http.ResponseWriter, r *http.Request) {
		p.mu.Lock()
		defer p.mu.Unlock()
		sid := p.session(w, r)
		if r.FormValue("username") != Username || r.FormValue("password") != Password || r.FormValue("captcha") != Captcha {
			fmt.Fprintf(w, page, `<p id="error">Invalid credentials or captcha</p>`)
			return
		}
		p.stage[sid] = "otp"
		fmt.Fprintf(w, page, `<form method="post" action="/otp"><p>A one-time PIN was sent to your registered mobile.</p>
<input id="otp" name="otp"><button id="otp-btn" type="submit">Verify</button></form>`)
	})
	mux.HandleFunc("/otp", func(w http.ResponseWriter, r *http.Request) {
		p.mu.Lock()
		defer p.mu.Unlock()
		sid := p.session(w, r)
		if p.stage[sid] != "otp" || r.FormValue("otp") != OTP {
			fmt.Fprintf(w, page, `<p id="error">Invalid OTP</p>`)
			return
		}
		p.stage[sid] = "in"
		fmt.Fprintf(w, page, `<form method="post" action="/upload" enctype="multipart/form-data">
<label>Return period <select id="period" name="period"><option value="">--</option>`+periodOptions()+`</select></label>
<input id="file" name="file" type="file"><button id="submit-btn" type="submit">Submit return</button></form>`)
	})
	mux.HandleFunc("/upload", func(w http.ResponseWriter, r *http.Request) {
		p.mu.Lock()
		defer p.mu.Unlock()
		sid := p.session(w, r)
		if p.stage[sid] != "in" {
			http.Error(w, "not logged in", http.StatusUnauthorized)
			return
		}
		f, hdr, err := r.FormFile("file")
		if err != nil {
			fmt.Fprintf(w, page, `<p id="error">No file</p>`)
			return
		}
		defer f.Close()
		h := sha256.New()
		_, _ = io.Copy(h, f)
		ref := fmt.Sprintf("MOCK-%06d", len(p.Received)+1)
		p.Received = append(p.Received, Upload{Filename: hdr.Filename, SHA256: hex.EncodeToString(h.Sum(nil)), Reference: ref, Period: r.FormValue("period")})
		fmt.Fprintf(w, page, fmt.Sprintf(`<div id="confirmation">Your return %s for period %s was received. Reference No: <b id="ref">%s</b></div>`,
			html.EscapeString(hdr.Filename), html.EscapeString(r.FormValue("period")), ref))
	})
	p.cpfRoutes(mux)
	return mux
}

func (p *Portal) cpfRoutes(mux *http.ServeMux) {
	mux.HandleFunc("/cpf/", func(w http.ResponseWriter, r *http.Request) {
		p.mu.Lock()
		defer p.mu.Unlock()
		p.session(w, r)
		fmt.Fprintf(w, page, `<h2>Log in with Singpass</h2>
<div id="qr" style="width:180px;height:180px;background:repeating-linear-gradient(45deg,#000 0 6px,#fff 6px 12px)"></div>
<p>Scan with the Singpass app</p>
<script>setInterval(async()=>{const r=await fetch('/cpf/qr-status');if((await r.text())==='ok')location='/cpf/home'},300)</script>`)
	})
	mux.HandleFunc("/cpf/qr-status", func(w http.ResponseWriter, r *http.Request) {
		p.mu.Lock()
		defer p.mu.Unlock()
		sid := p.session(w, r)
		if p.qrApproved {
			p.stage[sid] = "cpf"
			_, _ = w.Write([]byte("ok"))
			return
		}
		_, _ = w.Write([]byte("wait"))
	})
	form := func(w http.ResponseWriter, sid string) {
		var rows strings.Builder
		for _, l := range p.cpfLines[sid] {
			fmt.Fprintf(&rows, "<tr><td>%s</td><td>%s</td><td>%s</td></tr>", html.EscapeString(l.NRIC), html.EscapeString(l.OW), html.EscapeString(l.AW))
		}
		fmt.Fprintf(w, page, `<div id="dashboard"><h2>Submit contributions</h2>
<form method="post" action="/cpf/line"><label>Month <select id="month" name="month"><option value="">--</option>`+periodOptions()+`</select></label>
<input id="nric" name="nric" placeholder="NRIC/FIN"><input id="ow" name="ow" placeholder="Ordinary wages"><input id="aw" name="aw" placeholder="Additional wages">
<button id="add-line" type="submit">Add employee</button></form>
<table id="lines">`+rows.String()+`</table>
<form method="post" action="/cpf/review"><button id="review-btn" type="submit">Review</button></form></div>`)
	}
	mux.HandleFunc("/cpf/home", func(w http.ResponseWriter, r *http.Request) {
		p.mu.Lock()
		defer p.mu.Unlock()
		sid := p.session(w, r)
		if p.stage[sid] != "cpf" {
			http.Error(w, "not logged in", http.StatusUnauthorized)
			return
		}
		form(w, sid)
	})
	mux.HandleFunc("/cpf/line", func(w http.ResponseWriter, r *http.Request) {
		p.mu.Lock()
		defer p.mu.Unlock()
		sid := p.session(w, r)
		if p.stage[sid] != "cpf" {
			http.Error(w, "not logged in", http.StatusUnauthorized)
			return
		}
		if m := r.FormValue("month"); m != "" {
			p.cpfMonth[sid] = m
		}
		p.cpfLines[sid] = append(p.cpfLines[sid], CPFLine{NRIC: r.FormValue("nric"), OW: r.FormValue("ow"), AW: r.FormValue("aw")})
		form(w, sid)
	})
	mux.HandleFunc("/cpf/review", func(w http.ResponseWriter, r *http.Request) {
		p.mu.Lock()
		defer p.mu.Unlock()
		sid := p.session(w, r)
		if p.stage[sid] != "cpf" {
			http.Error(w, "not logged in", http.StatusUnauthorized)
			return
		}
		fmt.Fprintf(w, page, fmt.Sprintf(`<div id="review">Month %s · %d employees</div>
<form method="post" action="/cpf/submit"><button id="submit-btn" type="submit">Submit and pay</button></form>`,
			html.EscapeString(p.cpfMonth[sid]), len(p.cpfLines[sid])))
	})
	mux.HandleFunc("/cpf/submit", func(w http.ResponseWriter, r *http.Request) {
		p.mu.Lock()
		defer p.mu.Unlock()
		sid := p.session(w, r)
		if p.stage[sid] != "cpf" {
			http.Error(w, "not logged in", http.StatusUnauthorized)
			return
		}
		no := fmt.Sprintf("CPF%08d", len(p.CPF)+1)
		p.CPF = append(p.CPF, CPFSubmission{Month: p.cpfMonth[sid], Lines: p.cpfLines[sid], Number: no})
		p.cpfLines[sid] = nil
		fmt.Fprintf(w, page, `<div id="done">Submission number: <b id="submission-no">`+no+`</b></div>`)
	})
}

func periodOptions() string {
	var b strings.Builder
	now := time.Now()
	for i := 18; i >= 0; i-- {
		fmt.Fprintf(&b, "<option>%s</option>", now.AddDate(0, -i, 0).Format("2006-01"))
	}
	return b.String()
}
