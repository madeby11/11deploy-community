package main

import (
	"bytes"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/go-webauthn/webauthn/protocol"
	"github.com/go-webauthn/webauthn/webauthn"
	"golang.org/x/crypto/argon2"
	"golang.org/x/term"
)

// A fresh random ID on every reset invalidates both outstanding challenges
// and bearer tokens, even if the operator reuses the same panel hostname.
type administrator struct {
	ID, Name string
	Salt     string
	Hash     []byte
	Keys     webauthn.Credentials
}

func (a administrator) WebAuthnID() []byte                         { return []byte(a.ID) }
func (a administrator) WebAuthnName() string                       { return a.Name }
func (a administrator) WebAuthnDisplayName() string                { return a.Name }
func (a administrator) WebAuthnCredentials() []webauthn.Credential { return a.Keys }

func (a administrator) digest(password []byte) []byte {
	return argon2.IDKey(password, []byte(a.Salt), 2, 32*1024, 1, 32)
}
func adminPath(root, id string) string { return filepath.Join(root, "admin-"+id+".json") }
func (a administrator) save(root string) error {
	data, err := json.Marshal(a)
	if err != nil {
		return err
	}
	return writeFile(adminPath(root, a.ID), data)
}
func (h *Host) setupAdmin(args []string) error {
	if !h.Public {
		return errors.New("HTTPS access requires a public gateway. Use the SSH tunnel in local mode")
	}
	if len(args) == 1 && args[0] == "off" {
		return h.setAdmin("", "")
	}
	reset := len(args) == 3 && args[0] == "reset"
	if reset {
		args = args[1:]
	}
	if len(args) != 2 {
		return errors.New(usage)
	}
	if h.AdminID != "" && !reset {
		return errors.New("administrator already configured. Use admin reset USER DOMAIN to replace the password and revoke all passkeys")
	}
	name, domain := args[0], strings.ToLower(args[1])
	if !regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,63}$`).MatchString(name) {
		return errors.New("invalid admin username")
	}
	if err := h.validateDomain("", domain); err != nil {
		return err
	}
	read := func(prompt string) ([]byte, error) {
		fmt.Fprint(os.Stderr, prompt)
		b, err := term.ReadPassword(int(os.Stdin.Fd()))
		fmt.Fprintln(os.Stderr)
		return b, err
	}
	pass, err := read("New admin password (15–256 characters): ")
	if err != nil {
		return errors.New("use an interactive terminal to enter the password")
	}
	defer clear(pass)
	if n := utf8.RuneCount(pass); n < 15 || n > 256 || !utf8.Valid(pass) {
		return errors.New("use 15–256 characters")
	}
	again, err := read("Confirm password: ")
	defer clear(again)
	if err != nil || !bytes.Equal(pass, again) {
		return errors.New("passwords do not match")
	}
	a := administrator{ID: randomID(16), Name: name, Salt: randomID(16)}
	a.Hash = a.digest(pass)
	if err = a.save(h.Root); err != nil {
		return err
	}
	if err = h.setAdmin(domain, a.ID); err != nil {
		if current, checkErr := readHost(h.Root); checkErr == nil && current.AdminID != a.ID {
			err = errors.Join(err, os.Remove(adminPath(h.Root, a.ID)))
		}
		return err
	}
	fmt.Println("Sign in at https://" + domain + " once DNS and the certificate are ready.")
	return nil
}
func (h *Host) setAdmin(domain, id string) error {
	before, oldID := h.config(), h.AdminID
	h.PanelDomain, h.AdminID = domain, id
	if err := writeFile(h.file(), h.config()); err != nil {
		return err
	}
	var reloadErr error
	if err := h.reload(); err != nil && id == "" {
		// The gateway handler checks the snapshot on every request. Never
		// restore revoked access when the proxy is temporarily unavailable.
		reloadErr = errors.New("HTTPS panel disabled, gateway reload failed. Run 11deploy init --public after recovery")
	} else if err != nil {
		if writeFile(h.file(), before) != nil || h.reload() != nil {
			return errors.New("gateway rollback failed. Check the gateway before retrying")
		}
		return errors.New("gateway reload failed, previous configuration restored")
	}
	if oldID != "" {
		if err := os.Remove(adminPath(h.Root, oldID)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return errors.New("panel access changed, but old account file cleanup failed")
		}
	}
	return reloadErr
}

// Only the Caddy container has this directory mounted. The TCP listener
// remains loopback-only and cannot be used to impersonate this listener.
func (p *panel) gatewayHTTP(w http.ResponseWriter, r *http.Request) {
	h, err := readHost(p.root)
	if err != nil || !h.Public || h.AdminID == "" || r.Host != h.PanelDomain || r.Header.Get("X-Forwarded-Proto") != "https" || r.URL.Path == "/healthz" || r.URL.Path == "/api/pair" {
		http.NotFound(w, r)
		return
	}
	if r.URL.Path == "/hooks/github" {
		p.webhook(w, r, h)
		return
	}
	p.handle(w, r, h.AdminID)
}
func (p *panel) listenGateway() (net.Listener, error) {
	path := filepath.Join(p.root, "gateway", "panel.sock")
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	ln, err := net.Listen("unix", path)
	if err != nil {
		return nil, err
	}
	if err = os.Chmod(path, 0600); err != nil {
		ln.Close()
		return nil, err
	}
	return ln, nil
}

type ceremony struct {
	data              webauthn.SessionData
	expires           time.Time
	admin, enrollment string
}
type loginState struct {
	mu         sync.Mutex
	challenges map[string]ceremony
	failures   int
	until      time.Time
}

func (p *panel) adminAction(w http.ResponseWriter, r *http.Request, id string) {
	// Bound concurrent hashing and storage updates. SSH remains independent.
	l := &p.login
	r.Body = http.MaxBytesReader(w, r.Body, 65536)
	body, err := io.ReadAll(r.Body)
	if err != nil {
		http.Error(w, "Invalid request", 400)
		return
	}
	if !l.mu.TryLock() {
		http.Error(w, "Sign-in busy. Try again.", 429)
		return
	}
	defer l.mu.Unlock()
	switch r.URL.Path {
	case "/api/passkey/enroll", "/api/passkey/save", "/api/passkey/remove":
		// Recheck the binding after reading the request body.
		if !p.authorized(w, r, id) {
			return
		}
	}
	var a administrator
	raw, err := os.ReadFile(adminPath(p.root, id))
	if err != nil || json.Unmarshal(raw, &a) != nil || a.ID != id {
		http.Error(w, "Account unavailable", 503)
		return
	}
	now := time.Now()
	denied := func() { http.Error(w, "Sign-in failed. Check your credentials and try again.", 403) }
	verify := func(login bool) bool {
		if !now.Before(l.until) {
			l.failures = 0
			l.until = now.Add(time.Minute)
		}
		if l.failures >= 6 {
			http.Error(w, "Too many attempts. Try again in a minute.", 429)
			return false
		}
		var input struct{ Username, Password string }
		if len(body) > 2048 || json.Unmarshal(body, &input) != nil || subtle.ConstantTimeCompare(a.Hash, a.digest([]byte(input.Password))) != 1 || login && input.Username != a.Name {
			l.failures++
			denied()
			return false
		}
		l.failures = 0
		return true
	}
	grant := func() {
		p.mu.Lock()
		defer p.mu.Unlock()
		if p.sessionCount(id) >= 32 {
			http.Error(w, "Too many active sessions", 429)
			return
		}
		token := randomID(32)
		p.sessions[token] = session{Until: now.Add(8 * time.Hour), AdminID: id}
		respond(w, map[string]string{"id": token})
	}
	save := func() bool {
		if a.save(p.root) != nil {
			http.Error(w, "Cannot save credential", 503)
			return false
		}
		return true
	}
	path := r.URL.Path
	switch path {
	case "/api/login":
		if verify(true) {
			grant()
		}
		return
	case "/api/passkey/remove":
		if !verify(false) {
			return
		}
		a.Keys = nil
		if save() {
			l.challenges = nil
			p.mu.Lock()
			for k, s := range p.sessions {
				if s.AdminID == id && k != bearer(r) {
					delete(p.sessions, k)
				}
			}
			p.mu.Unlock()
			respond(w, true)
		}
		return
	}
	const ttl = 2 * time.Minute
	timeout := webauthn.TimeoutConfig{Timeout: ttl, TimeoutUVD: ttl, Enforce: true}
	wa, err := webauthn.New(&webauthn.Config{
		RPID: r.Host, RPDisplayName: "11Deploy", RPOrigins: []string{"https://" + r.Host},
		Timeouts:               webauthn.TimeoutsConfig{Login: timeout, Registration: timeout},
		AuthenticatorSelection: protocol.AuthenticatorSelection{UserVerification: protocol.VerificationRequired},
	})
	if err != nil {
		http.Error(w, "Passkeys unavailable", 503)
		return
	}
	if l.challenges == nil {
		l.challenges = make(map[string]ceremony)
	}
	for k, v := range l.challenges {
		if !now.Before(v.expires) || v.admin != id {
			delete(l.challenges, k)
		}
	}
	enrolling := path == "/api/passkey/enroll" || path == "/api/passkey/save"
	binding := ""
	if enrolling {
		binding = bearer(r)
	}
	switch path {
	case "/api/passkey/begin", "/api/passkey/enroll":
		if len(l.challenges) >= 64 {
			http.Error(w, "Too many requests. Try again later.", 429)
			return
		}
		var options any
		var data *webauthn.SessionData
		if enrolling {
			if !verify(false) {
				return
			}
			if len(a.Keys) >= 8 {
				http.Error(w, "Remove existing passkeys first.", 409)
				return
			}
			options, data, err = wa.BeginRegistration(a, webauthn.WithResidentKeyRequirement(protocol.ResidentKeyRequirementRequired), webauthn.WithExclusions(a.Keys.CredentialDescriptors()))
		} else {
			options, data, err = wa.BeginDiscoverableLogin(webauthn.WithUserVerification(protocol.VerificationRequired))
		}
		if err != nil {
			denied()
			return
		}
		nonce := randomID(24)
		l.challenges[nonce] = ceremony{*data, now.Add(ttl), id, binding}
		respond(w, map[string]any{"request": nonce, "options": options})
	case "/api/passkey/finish", "/api/passkey/save":
		var in struct {
			Request    string
			Credential json.RawMessage
		}
		if json.Unmarshal(body, &in) != nil {
			denied()
			return
		}
		c, ok := l.challenges[in.Request]
		delete(l.challenges, in.Request)
		if !ok || c.enrollment != binding {
			denied()
			return
		}
		r.Body = io.NopCloser(bytes.NewReader(in.Credential))
		if enrolling {
			key, err := wa.FinishRegistration(a, c.data, r)
			if err != nil || !key.Flags.UserVerified || len(a.Keys) >= 8 {
				denied()
				return
			}
			for _, existing := range a.Keys {
				if bytes.Equal(existing.ID, key.ID) {
					denied()
					return
				}
			}
			a.Keys = append(a.Keys, *key)
			if save() {
				respond(w, true)
			}
			return
		}
		_, key, err := wa.FinishPasskeyLogin(func(rawID, userHandle []byte) (webauthn.User, error) {
			if !bytes.Equal(a.WebAuthnID(), userHandle) {
				return nil, errors.New("unknown account")
			}
			return a, nil
		}, c.data, r)
		if err != nil || !key.Flags.UserVerified || key.Authenticator.CloneWarning {
			denied()
			return
		}
		for i, existing := range a.Keys {
			if bytes.Equal(existing.ID, key.ID) {
				a.Keys[i] = *key
				if save() {
					grant()
				}
				return
			}
		}
		denied()
	default:
		http.NotFound(w, r)
	}
}
func bearer(r *http.Request) string {
	token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok {
		return ""
	}
	return token
}
