package main

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

type githubApp struct {
	ID     int64  `json:"id"`
	Slug   string `json:"slug"`
	PEM    string `json:"pem"`
	Secret string `json:"webhook_secret"`
}

type registration struct {
	State, Host string
	Until       time.Time
}

var errAppBusy = errors.New("another operation is running, waiting to finish GitHub setup")

func (p *panel) registerApp(r *http.Request, code, state string) (any, error) {
	key := bearer(r)
	p.mu.Lock()
	s, ok := p.sessions[key]
	if !ok || s.AdminID == "" || githubAccess(p.root) != "none" {
		p.mu.Unlock()
		return nil, errors.New("start from the HTTPS panel with no existing GitHub connection")
	}
	if r.URL.Path == "/api/github/app/start" {
		setup := registration{randomID(24), r.Host, time.Now().Add(10 * time.Minute)}
		s.Setup = setup
		p.sessions[key] = s
		p.mu.Unlock()
		origin := "https://" + r.Host
		return map[string]any{"state": setup.State, "manifest": map[string]any{
			"name": "11Deploy-" + randomID(6), "url": origin, "redirect_url": origin + "/", "public": false,
			"hook_attributes":     map[string]any{"url": origin + "/hooks/github", "active": true},
			"default_permissions": map[string]string{"contents": "read"}, "default_events": []string{"push"},
		}}, nil
	}
	if s.Setup.Host != r.Host || s.Setup.State != state || time.Now().After(s.Setup.Until) || !regexp.MustCompile(`^[a-zA-Z0-9_-]{1,256}$`).MatchString(code) {
		p.mu.Unlock()
		return nil, errors.New("GitHub setup expired or changed, start again")
	}
	h, err := openHost(p.root, false, false)
	if err != nil {
		p.mu.Unlock()
		return nil, errAppBusy
	}
	s.Setup = registration{}
	p.sessions[key] = s
	p.mu.Unlock()
	defer h.close()
	if githubAccess(p.root) != "none" || h.AdminID != s.AdminID || h.PanelDomain != r.Host {
		return nil, errors.New("panel settings changed, reload before connecting")
	}
	var app githubApp
	if err = appAPI("POST", "app-manifests/"+code+"/conversions", "", &app); err != nil {
		return nil, err
	}
	if _, err := jwt.ParseRSAPrivateKeyFromPEM([]byte(app.PEM)); err != nil || app.ID <= 0 || app.Secret == "" || !regexp.MustCompile(`^[a-zA-Z0-9-]{1,100}$`).MatchString(app.Slug) {
		return nil, errors.New("invalid GitHub App registration")
	}
	b, _ := json.Marshal(panelCredential{Version: randomID(16), App: &app})
	if len(b) > 8192 || writeFile(filepath.Join(p.root, panelToken), b) != nil {
		return nil, errors.New("could not save GitHub App on the host")
	}
	return true, nil
}

// Never follow a redirect with a signed assertion or include a URL containing
// a temporary conversion code in an error.
func appAPI(method, path, auth string, out any) error {
	req, err := http.NewRequest(method, "https://api.github.com/"+path, nil)
	if err != nil {
		return errors.New("invalid GitHub App request")
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "11Deploy")
	if auth != "" {
		req.Header.Set("Authorization", "Bearer "+auth)
	}
	client := http.Client{Timeout: 20 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := client.Do(req)
	if err != nil {
		return errors.New("could not reach GitHub Apps")
	}
	defer res.Body.Close()
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return fmt.Errorf("GitHub App returned HTTP %d, check installation access", res.StatusCode)
	}
	return decodeGitHub(res.Body, out)
}

type grant struct {
	Token   string    `json:"token"`
	Expires time.Time `json:"expires_at"`
}

var installation struct {
	sync.Mutex
	version string
	grant
}

func (c panelCredential) appToken() (string, error) {
	installation.Lock()
	defer installation.Unlock()
	now := time.Now()
	if installation.version == c.Version && now.Add(time.Minute).Before(installation.Expires) {
		return installation.Token, nil
	}
	a := c.App
	key, err := jwt.ParseRSAPrivateKeyFromPEM([]byte(a.PEM))
	if err != nil {
		return "", errors.New("check GitHub App credentials")
	}
	assertion, err := jwt.NewWithClaims(jwt.SigningMethodRS256, jwt.RegisteredClaims{Issuer: strconv.FormatInt(a.ID, 10), IssuedAt: jwt.NewNumericDate(now.Add(-time.Minute)), ExpiresAt: jwt.NewNumericDate(now.Add(8 * time.Minute))}).SignedString(key)
	if err != nil {
		return "", errors.New("cannot authenticate GitHub App")
	}
	var installs []struct{ ID int64 }
	if err = appAPI("GET", "app/installations?per_page=2", assertion, &installs); err != nil {
		return "", err
	}
	if len(installs) != 1 || installs[0].ID <= 0 {
		return "", errors.New("install the app on one account, select repositories and refresh")
	}
	var g grant
	if err = appAPI("POST", fmt.Sprintf("app/installations/%d/access_tokens", installs[0].ID), assertion, &g); err != nil {
		return "", err
	}
	if g.Token == "" || !g.Expires.After(now) {
		return "", errors.New("invalid GitHub App grant")
	}
	installation.grant = g
	installation.version = c.Version
	return g.Token, nil
}

// A signed delivery wakes the normal branch checker. Never build a revision
// or fetch a URL supplied by a webhook.
func (p *panel) webhook(w http.ResponseWriter, r *http.Request, h *Host) {
	if r.Method != "POST" || githubAccess(p.root) != "panel" {
		http.NotFound(w, r)
		return
	}
	c, err := savedConnection(p.root)
	if err != nil || c.App == nil || c.App.Secret == "" {
		http.NotFound(w, r)
		return
	}
	digest, ok := strings.CutPrefix(r.Header.Get("X-Hub-Signature-256"), "sha256=")
	signature, err := hex.DecodeString(digest)
	if !ok || err != nil || len(signature) != sha256.Size {
		http.Error(w, "invalid signature", 403)
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 2<<20))
	if err != nil {
		http.Error(w, "invalid delivery", 413)
		return
	}
	mac := hmac.New(sha256.New, []byte(c.App.Secret))
	mac.Write(body)
	if !hmac.Equal(mac.Sum(nil), signature) {
		http.Error(w, "invalid signature", 403)
		return
	}
	var push struct {
		Ref        string
		Deleted    bool
		Repository struct{ ID int64 }
	}
	if r.Header.Get("X-GitHub-Event") == "push" && json.Unmarshal(body, &push) == nil && !push.Deleted && push.Repository.ID > 0 {
		for _, site := range h.Sites {
			g := site.Active.GitHub
			if g != nil && g.Auto && g.ID == push.Repository.ID && push.Ref == "refs/heads/"+g.Branch {
				p.mu.Lock()
				if p.pendingPush == nil {
					p.pendingPush = map[watchedBranch]bool{}
				}
				p.pendingPush[watchedBranch{g.ID, g.Branch}] = true
				p.mu.Unlock()
				select {
				case p.wake <- struct{}{}:
				default:
				}
				break
			}
		}
	}
	w.WriteHeader(http.StatusNoContent)
}
