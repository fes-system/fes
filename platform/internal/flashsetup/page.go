package flashsetup

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"html/template"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"
)

const tokenLife = 15 * time.Minute

// View is what the page and the light show.
type View struct {
	State      State
	Working    bool
	Step       string
	Percent    int
	Problem    string
	CanInstall bool
}

// Page is the setup page. Only a press on its own button can start the change:
// the request must come from the page's own address, by one of the board's own
// names, with a token that the page handed out and that works once.
type Page struct {
	// Host is the board's name on the network, without a port.
	Host string

	mu      sync.Mutex
	view    View
	tokens  map[string]time.Time
	now     func() time.Time
	started chan struct{}
}

// NewPage makes a page for one board name.
func NewPage(host string) *Page {
	return &Page{Host: host, tokens: map[string]time.Time{}, now: time.Now, started: make(chan struct{}, 1)}
}

// Started delivers one value for each accepted press of the button.
func (p *Page) Started() <-chan struct{} { return p.started }

// Show replaces what the page shows.
func (p *Page) Show(view View) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.view = view
}

// Now returns what the page shows.
func (p *Page) Now() View {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.view
}

// ServeHTTP implements http.Handler.
func (p *Page) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	h := w.Header()
	h.Set("Cache-Control", "no-store")
	h.Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; form-action 'self'; frame-ancestors 'none'; base-uri 'none'")
	h.Set("X-Frame-Options", "DENY")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "same-origin")
	// A foreign name that points here (DNS rebinding) is refused too.
	if !p.ownHost(r) {
		http.Error(w, "Open this page by the board's own name or address.", http.StatusMisdirectedRequest)
		return
	}
	switch {
	case r.URL.Path == "/" && (r.Method == http.MethodGet || r.Method == http.MethodHead):
		p.render(w)
	case r.URL.Path == "/start" && r.Method == http.MethodPost:
		p.start(w, r)
	case r.URL.Path == "/" || r.URL.Path == "/start":
		http.Error(w, "Not allowed.", http.StatusMethodNotAllowed)
	default:
		http.NotFound(w, r)
	}
}

func (p *Page) ownHost(r *http.Request) bool {
	host := r.Host
	if name, _, err := net.SplitHostPort(host); err == nil {
		host = name
	}
	if strings.EqualFold(strings.TrimSuffix(host, "."), p.Host) {
		return true
	}
	local, ok := r.Context().Value(http.LocalAddrContextKey).(*net.TCPAddr)
	address := net.ParseIP(strings.Trim(host, "[]"))
	return ok && address != nil && address.Equal(local.IP)
}

func (p *Page) start(w http.ResponseWriter, r *http.Request) {
	site := r.Header.Get("Sec-Fetch-Site")
	if r.Header.Get("Origin") != "http://"+r.Host || site != "" && site != "same-origin" {
		http.Error(w, "This request did not come from the setup page.", http.StatusForbidden)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	if err := r.ParseForm(); err != nil {
		http.Error(w, "Bad request.", http.StatusBadRequest)
		return
	}
	p.mu.Lock()
	accepted := p.useToken(r.PostForm.Get("token"))
	if accepted && p.view.CanInstall && !p.view.Working {
		p.view.Working, p.view.CanInstall, p.view.Step = true, false, "Starting"
		p.tokens = map[string]time.Time{}
		p.started <- struct{}{}
	}
	p.mu.Unlock()
	if !accepted {
		http.Error(w, "The page was out of date. Go back, reload it and press the button again.", http.StatusForbidden)
		return
	}
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

// useToken removes the token, so it works once. The caller holds the lock.
func (p *Page) useToken(given string) bool {
	found := false
	for token, expires := range p.tokens {
		if !p.now().Before(expires) {
			delete(p.tokens, token)
		} else if subtle.ConstantTimeCompare([]byte(token), []byte(given)) == 1 {
			delete(p.tokens, token)
			found = true
		}
	}
	return found
}

// newToken keeps at most 32 tokens. The caller holds the lock.
func (p *Page) newToken() string {
	p.useToken("")
	for len(p.tokens) >= 32 {
		oldest := ""
		for token, expires := range p.tokens {
			if oldest == "" || expires.Before(p.tokens[oldest]) {
				oldest = token
			}
		}
		delete(p.tokens, oldest)
	}
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		panic(err)
	}
	token := hex.EncodeToString(raw)
	p.tokens[token] = p.now().Add(tokenLife)
	return token
}

func (p *Page) render(w http.ResponseWriter) {
	p.mu.Lock()
	data := struct {
		View
		Token string
	}{View: p.view}
	if data.CanInstall && !data.Working {
		data.Token = p.newToken()
	}
	p.mu.Unlock()
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_ = page.Execute(w, data)
}

var page = template.Must(template.New("page").Parse(`<!DOCTYPE html>
<html lang="en"><head><meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
{{if or .Working (not .State)}}<meta http-equiv="refresh" content="3">{{end}}
<title>FES setup</title>
<style>
body{font:1.1rem/1.5 system-ui,sans-serif;max-width:38rem;margin:2rem auto;padding:0 1rem;color:#111;background:#fff}
button{font:inherit;font-weight:600;padding:.8rem 1.4rem;border:0;border-radius:.4rem;background:#0b57d0;color:#fff}
progress{width:100%;height:1.5rem}
.warn{border-left:.4rem solid #b3261e;padding:.2rem 1rem;background:#fdeceb}
</style></head><body><h1>FES setup</h1>
{{if .Working}}
<p class="warn"><strong>Do not switch the board off.</strong></p>
<p>{{.Step}}</p><progress max="100" value="{{.Percent}}">{{.Percent}}%</progress>
{{else if or .CanInstall (eq .State "factory" "interrupted" "restored" "broken")}}
{{if eq .State "factory"}}
<p>This board still has its factory start-up memory (flash). FES needs to change it once.
The old contents are saved on the card first.</p>
{{else if eq .State "unknown"}}
<p>The start-up memory (flash) of this board holds something this setup does not know: most likely other software for this board put it there. FES can replace it.</p>
<p>All the old contents are saved on the card first, in the folder fes. <strong>The other software may not start any more afterwards.</strong> If you want to keep it, don't press the button: switch the board off and take the card out.</p>
<p class="warn">If the power fails during this change, the board might only start again after a repair over its USB cable.</p>
{{else if eq .State "interrupted"}}
<p>The change was cut off before it finished. It goes on by itself.</p>
{{else if eq .State "restored"}}
<p>The change did not work. The old contents are back and checked, so the board is as it was.</p>
{{else}}
<p class="warn"><strong>Do not switch the board off.</strong> The change failed and the old contents are not back yet. Press the button to try again.</p>
{{end}}
{{if .CanInstall}}
<p>While it runs, the light marked HPS_LED on the board blinks fast. Do not switch the board off or press its buttons until this page says it is done: it might not start again.</p>
<form method="post" action="/start"><input type="hidden" name="token" value="{{.Token}}">
<button type="submit">{{if eq .State "factory"}}Set up this board{{else if eq .State "unknown"}}Replace this flash{{else}}Try again{{end}}</button></form>
{{end}}
{{else if eq .State "installed"}}
<p><strong>Done and checked.</strong> Switch the board's power off, then on again. A restart without switching off is not enough.</p>
{{else if eq .State "no-reply"}}
<p class="warn">The board's flash stopped answering, so nothing more can be done now. If a change was running, the board might not start again after it is switched off. Leave it on and ask for help.</p>
{{else if eq .State "unknown"}}
<p>The flash of this board holds something this setup does not know. Nothing was changed.</p>
{{else}}
<p>Checking the board. This takes a minute or two, and nothing is changed. The page goes on by itself.</p>
{{if .Step}}<p>{{.Step}}</p>{{end}}<progress max="100" value="{{.Percent}}">{{.Percent}}%</progress>
{{end}}
{{if .Problem}}<p>Details: {{.Problem}}</p>{{end}}
</body></html>
`))
