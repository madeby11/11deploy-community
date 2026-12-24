package main

import (
	"bytes"
	"crypto/hmac"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

func TestDeploymentSettings(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	root := t.TempDir()
	h, err := openHost(root, true, true)
	if err != nil {
		t.Fatal(err)
	}
	defer h.close()
	for _, d := range []string{"localhost", "127.0.0.1", "x.test", "https://example.com", "a..example.org", "*.local"} {
		if h.setDomain("", d) == nil {
			t.Fatal("accepted invalid domain")
		}
	}
	if h.setDomain("", "*.Apps.Example.com") != nil || h.domainSuffix() != "apps.example.com" || h.setDomain("", "") == nil {
		t.Fatal("default or stale domain")
	}
	h.PanelDomain = "demo.apps.example.com"
	r := httptest.NewRequest("POST", "/", strings.NewReader("name=demo&type=image"))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if err := h.upload(r); err == nil || !strings.Contains(err.Error(), "reserved") {
		t.Fatal("default did not respect panel reservation", err)
	}
	v := map[string]string{}
	marker := randomID(16)
	if applyEnv(v, "STAGE=one\r\nEMPTY=\r\nDATA="+marker+"=") != nil || applyEnv(v, "STAGE=two\n-EMPTY") != nil || len(v) != 2 || v["DATA"] != marker+"=" || v["STAGE"] != "two" {
		t.Fatal("bad environment patch")
	}
	for _, invalid := range []string{"INHERIT", "A=1\n-A", "1FOO=a", "-=b", "K=ok\rOTHER=bad", "A=\x00", " =no", "A=" + strings.Repeat("x", maxEnvironment)} {
		if applyEnv(map[string]string{}, invalid) == nil {
			t.Fatal("invalid environment accepted")
		}
	}
	s := Spec{Name: "demo", Domain: h.PanelDomain}
	if h.deployWithEnv(s, "DATA="+marker) == nil {
		t.Fatal("expected invalid candidate")
	}
	if files, _ := filepath.Glob(h.envPrefix(s.Name) + "*"); len(files) != 0 {
		t.Fatal("failed release left variables")
	}
	s.EnvFile = filepath.Join(root, "external")
	if h.editable(s) {
		t.Fatal("external path editable")
	}
	s.EnvFile = h.envPrefix(s.Name) + randomID(16) + ".list"
	if writeFile(s.EnvFile, []byte("DATA="+marker)) != nil {
		t.Fatal("write failed")
	}
	h.Sites[s.Name] = Site{Active: Release{Spec: s, ID: "first"}}
	status, _ := json.Marshal(h.status())
	if !bytes.Contains(status, []byte(`"Variables":["DATA"]`)) || bytes.Contains(status, []byte(marker)) || bytes.Contains(h.config(), []byte(marker)) {
		t.Fatal("unexpected variable exposure")
	}
	h.removeUnusedEnv(s)
	if _, err := os.Stat(s.EnvFile); err != nil {
		t.Fatal("active file removed")
	}
	delete(h.Sites, s.Name)
	h.removeUnusedEnv(s)
	if _, err := os.Stat(s.EnvFile); !os.IsNotExist(err) {
		t.Fatal("retired file still present")
	}
}
func TestLogTail(t *testing.T) {
	var b logTail
	b.reset("first", "run")
	marker := randomID(16)
	b.Write([]byte("starting\nAutho"))
	b.Write([]byte("rization: Bearer " + marker + "\n" + strings.Repeat("x", 8193) + marker + "\n"))
	if strings.Contains(b.text("first", "run"), marker) || b.text("other", "") != "" || b.text("first", "previous") != "" || !strings.Contains(b.text("first", ""), "starting") {
		t.Fatal("incorrect masking or scope")
	}
	b.Write([]byte(strings.Repeat(strings.Repeat("x", 350)+"\n", 500)))
	b.Write([]byte("done"))
	b.flush()
	if out := b.text("first", ""); len(out) > tailSize || !strings.HasSuffix(out, "done\n") {
		t.Fatal("unbounded or incomplete tail")
	}
	b.reset("second", "new")
	if b.text("second", "") != "" {
		t.Fatal("stale log output")
	}
}

func TestAppRegistrationAndPush(t *testing.T) {
	root := t.TempDir()
	h, err := openHost(root, true, true)
	if err != nil {
		t.Fatal(err)
	}
	h.PanelDomain = "panel.example.com"
	h.AdminID = randomID(12)
	h.Sites["demo"] = Site{Active: Release{Spec: Spec{Name: "demo", GitHub: &GitHubSource{ID: 45, Branch: "main", Auto: true}}}}
	if err = writeFile(h.file(), h.config()); err != nil {
		t.Fatal(err)
	}
	h.close()
	id, other, local := randomID(16), randomID(16), randomID(16)
	s := session{AdminID: h.AdminID, Until: time.Now().Add(time.Hour)}
	p := panel{root: root, wake: make(chan struct{}, 1), sessions: map[string]session{id: s, other: s, local: {Until: s.Until}}}
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	app := githubApp{ID: 123, Slug: "example-app", PEM: string(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)})), Secret: randomID(32)}
	token := randomID(20)
	original := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = original })
	requests := 0
	http.DefaultTransport = transportFunc(func(r *http.Request) (*http.Response, error) {
		requests++
		var data any
		if r.URL.Host != "api.github.com" {
			t.Fatal("wrong host")
		}
		auth := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		if strings.HasPrefix(r.URL.Path, "/app/") {
			parsed, err := jwt.Parse(auth, func(t *jwt.Token) (any, error) { return &key.PublicKey, nil }, jwt.WithValidMethods([]string{"RS256"}), jwt.WithIssuer("123"))
			if err != nil || !parsed.Valid {
				t.Fatal("bad assertion")
			}
		}
		switch r.Method + " " + r.URL.Path {
		case "POST /app-manifests/registration/conversions":
			data = app
		case "GET /app/installations":
			data = []map[string]int{{"id": 7}}
		case "POST /app/installations/7/access_tokens":
			data = grant{token, time.Now().Add(time.Hour)}
		case "GET /installation/repositories":
			if auth != token {
				t.Fatal("wrong grant")
			}
			data = map[string]any{"repositories": []privateRepository{{Name: "one/private", ID: 45, Private: true}, {Name: "one/public", ID: 123}}}
		default:
			t.Fatal("unexpected API request")
		}
		body, _ := json.Marshal(data)
		return &http.Response{StatusCode: 200, Body: io.NopCloser(bytes.NewReader(body)), Request: r}, nil
	})
	call := func(action, session, body string, status int) string {
		t.Helper()
		origin := "https://" + h.PanelDomain
		if session == local {
			origin = "http://" + panelAddr
		}
		r := httptest.NewRequest("POST", origin+"/api/github/"+action, strings.NewReader(body))
		r.Header.Set("X-Forwarded-Proto", "https")
		r.Header.Set("Origin", origin)
		r.Header.Set("X-11Deploy", "1")
		r.Header.Set("Authorization", "Bearer "+session)
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		if session == local {
			p.ServeHTTP(w, r)
		} else {
			p.gatewayHTTP(w, r)
		}
		out := w.Body.String()
		if w.Code != status || strings.Contains(out, app.Secret) || strings.Contains(out, token) || strings.Contains(out, "PRIVATE KEY") {
			t.Fatalf("unexpected or sensitive %s response (%d)", action, w.Code)
		}
		return out
	}
	call("app/start", "", "{}", 401)
	call("app/start", local, "{}", 400)
	var setup struct {
		State    string
		Manifest struct {
			Redirect string `json:"redirect_url"`
		}
	}
	if json.Unmarshal([]byte(call("app/start", id, "{}", 200)), &setup) != nil || setup.State == "" || setup.Manifest.Redirect != "https://"+h.PanelDomain+"/" {
		t.Fatal("bad manifest")
	}
	body := `{"code":"registration","state":"` + setup.State + `"}`
	call("app/finish", other, body, 400)
	call("app/finish", id, "{}", 400)
	locked, err := openHost(root, false, false)
	if err != nil {
		t.Fatal(err)
	}
	call("app/finish", id, body, 409)
	locked.close()
	call("app/finish", id, body, 200)
	call("app/finish", id, body, 400)
	repos := call("repos", id, `{"page":1}`, 200)
	if !strings.Contains(repos, "one/private") || !strings.Contains(repos, "one/public") {
		t.Fatal("missing app repositories")
	}
	if v, err := githubToken(root); err != nil || v != token || requests != 4 {
		t.Fatal("grant not reused")
	}
	push := func(branch string, valid bool, want int) {
		data := `{"ref":"refs/heads/` + branch + `","repository":{"id":45}}`
		mac := hmac.New(sha256.New, []byte(app.Secret))
		mac.Write([]byte(data))
		if !valid {
			data += " "
		}
		r := httptest.NewRequest("POST", "https://"+h.PanelDomain+"/hooks/github", strings.NewReader(data))
		r.Header.Set("X-Forwarded-Proto", "https")
		r.Header.Set("X-GitHub-Event", "push")
		r.Header.Set("X-Hub-Signature-256", "sha256="+hex.EncodeToString(mac.Sum(nil)))
		w := httptest.NewRecorder()
		p.gatewayHTTP(w, r)
		if w.Code != want {
			t.Fatalf("push: %d", w.Code)
		}
	}
	push("main", false, 403)
	push("other", true, 204)
	if len(p.wake) != 0 {
		t.Fatal("unexpected check")
	}
	push("main", true, 204)
	push("main", true, 204)
	if len(p.wake) != 1 {
		t.Fatal("expected one pending check")
	}
	c, _ := savedConnection(root)
	call("disconnect", id, `{"version":"`+c.Version+`"}`, 200)
	push("main", true, 404)
}
