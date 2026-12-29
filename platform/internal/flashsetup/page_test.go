package flashsetup

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"
)

var tokenPattern = regexp.MustCompile(`name="token" value="([0-9a-f]{64})"`)

func ask(p *Page, method, target, host, body string, header map[string]string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, target, strings.NewReader(body))
	r.Host = host
	r = r.WithContext(context.WithValue(r.Context(), http.LocalAddrContextKey, net.Addr(&net.TCPAddr{IP: net.IPv4(192, 168, 1, 9), Port: 80})))
	if body != "" {
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	for k, v := range header {
		r.Header.Set(k, v)
	}
	w := httptest.NewRecorder()
	p.ServeHTTP(w, r)
	return w
}

func pageToken(t *testing.T, p *Page) string {
	t.Helper()
	match := tokenPattern.FindStringSubmatch(ask(p, "GET", "/", "fes-setup.local", "", nil).Body.String())
	if match == nil {
		t.Fatal("no token on the page")
	}
	return match[1]
}

func begun(p *Page) bool {
	select {
	case <-p.Started():
		return true
	default:
		return false
	}
}

func TestPageButton(t *testing.T) {
	for _, host := range []string{"fes-setup.local", "FES-Setup.local:80", "192.168.1.9"} {
		p := NewPage("fes-setup.local")
		p.Show(View{State: Factory, CanInstall: true})
		w := ask(p, "POST", "/start", host, url.Values{"token": {pageToken(t, p)}}.Encode(), map[string]string{"Origin": "http://" + host, "Sec-Fetch-Site": "same-origin"})
		if w.Code != http.StatusSeeOther || !begun(p) || !p.Now().Working {
			t.Fatal(host, w.Code, w.Body)
		}
		if body := ask(p, "GET", "/", host, "", nil).Body.String(); strings.Contains(body, "<button") || !strings.Contains(body, "Do not switch the board off") {
			t.Fatal(body)
		}
	}
}

func TestPageRefusesOtherSites(t *testing.T) {
	own := map[string]string{"Origin": "http://fes-setup.local"}
	for name, c := range map[string]struct {
		host   string
		header map[string]string
		token  string
		code   int
	}{
		"other site":              {"fes-setup.local", map[string]string{"Origin": "http://evil.example"}, "", 403},
		"no origin":               {"fes-setup.local", nil, "", 403},
		"null origin":             {"fes-setup.local", map[string]string{"Origin": "null"}, "", 403},
		"cross-site fetch":        {"fes-setup.local", map[string]string{"Origin": "http://fes-setup.local", "Sec-Fetch-Site": "cross-site"}, "", 403},
		"rebound foreign name":    {"evil.example", map[string]string{"Origin": "http://evil.example"}, "", 421},
		"another board's address": {"192.168.1.10", map[string]string{"Origin": "http://192.168.1.10"}, "", 421},
		"made-up token":           {"fes-setup.local", own, strings.Repeat("a", 64), 403},
		"empty token":             {"fes-setup.local", own, "none", 403},
	} {
		p := NewPage("fes-setup.local")
		p.Show(View{State: Factory, CanInstall: true})
		token := pageToken(t, p)
		if c.token != "" {
			token = strings.TrimPrefix(c.token, "none")
		}
		w := ask(p, "POST", "/start", c.host, url.Values{"token": {token}}.Encode(), c.header)
		if w.Code != c.code || begun(p) || p.Now().Working {
			t.Fatal(name, w.Code)
		}
	}
}

func TestPageToken(t *testing.T) {
	own := map[string]string{"Origin": "http://fes-setup.local"}
	now := time.Now()
	p := NewPage("fes-setup.local")
	p.now = func() time.Time { return now }
	p.Show(View{State: Factory, CanInstall: true})
	post := func(token string) int {
		return ask(p, "POST", "/start", "fes-setup.local", url.Values{"token": {token}}.Encode(), own).Code
	}
	old := pageToken(t, p)
	now = now.Add(tokenLife)
	if post(old) != 403 || begun(p) {
		t.Fatal("an old token works")
	}
	token := pageToken(t, p)
	if post(token) != 303 || !begun(p) {
		t.Fatal("a fresh token does not work")
	}
	p.Show(View{State: Restored, CanInstall: true})
	if post(token) != 403 || begun(p) {
		t.Fatal("a token works twice")
	}
	for range 100 {
		pageToken(t, p)
	}
	if len(p.tokens) > 32 {
		t.Fatal(len(p.tokens), "tokens kept")
	}
	if w := ask(p, "GET", "/start?token="+pageToken(t, p), "fes-setup.local", "", own); w.Code != 405 || begun(p) {
		t.Fatal("a link can start the change")
	}
}

func TestPageOffersNothingWhenItMustNot(t *testing.T) {
	for _, state := range []State{Unknown, Installed, NoReply, ""} {
		p := NewPage("fes-setup.local")
		p.Show(View{State: Factory, CanInstall: true})
		token := pageToken(t, p)
		p.Show(View{State: state, Problem: "<script>x</script>"})
		w := ask(p, "GET", "/", "fes-setup.local", "", nil)
		if strings.Contains(w.Body.String(), "<button") || strings.Contains(w.Body.String(), "<script") {
			t.Fatal(state, w.Body)
		}
		if w.Header().Get("X-Frame-Options") != "DENY" || w.Header().Get("Access-Control-Allow-Origin") != "" {
			t.Fatal(w.Header())
		}
		ask(p, "POST", "/start", "fes-setup.local", url.Values{"token": {token}}.Encode(), map[string]string{"Origin": "http://fes-setup.local"})
		if begun(p) {
			t.Fatal(state, "started")
		}
	}
}

func TestPageOffersToReplaceUnknownContents(t *testing.T) {
	p := NewPage("fes-setup.local")
	p.Show(View{State: Unknown, CanInstall: true})
	body := ask(p, "GET", "/", "fes-setup.local", "", nil).Body.String()
	for _, words := range []string{"Replace this flash", "saved on the card first", "may not start any more"} {
		if !strings.Contains(body, words) {
			t.Fatal(words, "is missing in", body)
		}
	}
	if strings.Contains(body, "Set up this board") {
		t.Fatal("the button does not say what it does")
	}
}

func TestPageDuringTheCheck(t *testing.T) {
	p := NewPage("fes-setup.local")
	p.Show(View{Step: "Reading the flash", Percent: 40})
	body := ask(p, "GET", "/", "fes-setup.local", "", nil).Body.String()
	for _, words := range []string{"Checking the board", "Reading the flash", `value="40"`, `http-equiv="refresh"`} {
		if !strings.Contains(body, words) {
			t.Fatal(words, "is missing in", body)
		}
	}
	if strings.Contains(body, "<button") || tokenPattern.MatchString(body) || len(p.tokens) != 0 {
		t.Fatal("a button before the check ended")
	}
	ask(p, "POST", "/start", "fes-setup.local", "token=", map[string]string{"Origin": "http://fes-setup.local"})
	if begun(p) || p.Now().Working {
		t.Fatal("started before the check ended")
	}
}
