package main

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestGitHubInputs(t *testing.T) {
	for _, raw := range []string{"https://github.com/one/project.git", "one/project", "git@github.com:one/project.git", "https://github.com/one/project/"} {
		g := GitHubSource{Repo: raw, Directory: "sites/front-end", Branch: "feat/v2"}
		if g.normalize() != nil || g.Repo != "one/project" {
			t.Error(raw)
		}
	}
	for _, g := range []GitHubSource{
		{Repo: "one/.."}, {Repo: "https://other.example/one/project"}, {Repo: "https://user@github.com/one/project"},
		{Repo: "one/project", Branch: "main?ref=other"}, {Repo: "one/project", Directory: "../src"}, {Repo: "one/project", Build: "shell"},
		{Repo: "one/project", Output: "dist\nRUN echo test"}, {Repo: "one/project", Branch: "main/.hidden"},
	} {
		if g.normalize() == nil {
			t.Errorf("accepted %+v", g)
		}
	}
}

func archive(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	w := zip.NewWriter(&buf)
	for name, body := range files {
		f, err := w.Create("repo-sha/" + name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = io.WriteString(f, body); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestExtractAndDetect(t *testing.T) {
	for _, tc := range []struct {
		file, build string
		fail        bool
	}{
		{"index.html", "static", false}, {"../index.html", "", true}, {"a/../index.html", "", true}, {".env", "", true}, {"app.key", "", true}, {"Dockerfile", "dockerfile", false}, {"package.json", "npm", true}, {"db.sql", "", true},
	} {
		dir := t.TempDir()
		b := archive(t, map[string]string{"app/" + tc.file: "content", "outside/.env": "excluded", "app/docs.md": "ignored"})
		z, err := zip.NewReader(bytes.NewReader(b), int64(len(b)))
		if err != nil {
			t.Fatal(err)
		}
		err = extractRepo(dir, z, "app")
		g := GitHubSource{}
		if err == nil {
			err = g.detect(dir)
		}
		if (err != nil) != tc.fail || (!tc.fail && g.Build != tc.build) {
			t.Errorf("%s: %q %v", tc.file, g.Build, err)
		}
	}
}

type transportFunc func(*http.Request) (*http.Response, error)

func (f transportFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

type branchFixture struct {
	sha               string
	files             map[string]string
	downloads, checks int
	unavailable       bool
}

func fakeGitHub(t *testing.T, root string) *branchFixture {
	t.Helper()
	fixture := &branchFixture{sha: strings.Repeat("a", 40), files: map[string]string{"index.html": "first"}}
	original := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = original })
	token := randomID(12)
	if err := os.WriteFile(filepath.Join(root, "github.token"), []byte(token), 0600); err != nil {
		t.Fatal(err)
	}
	http.DefaultTransport = transportFunc(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host != "api.github.com" && r.URL.Host != "codeload.github.com" {
			return original.RoundTrip(r)
		}
		res := &http.Response{StatusCode: 200, Header: http.Header{}, Request: r}
		var b []byte
		if r.URL.Host == "api.github.com" && r.Header.Get("Authorization") != "Bearer "+token {
			t.Fatal("missing token")
		}
		switch r.URL.Host + r.URL.Path {
		case "api.github.com/repositories/123":
			b = []byte(`{"id":123,"default_branch":"release/v1","private":true}`)
		case "api.github.com/repos/one/project", "api.github.com/repositories/456":
			b = []byte(`{"id":123,"default_branch":"release/v1"}`)
		case "api.github.com/repositories/123/git/ref/heads/release/v1":
			fixture.checks++
			b = []byte(fmt.Sprintf(`{"object":{"sha":%q}}`, fixture.sha))
		case "api.github.com/repositories/123/zipball/" + fixture.sha:
			if fixture.unavailable {
				res.StatusCode = 429
				break
			}
			res.StatusCode = 302
			res.Header.Set("Location", "https://codeload.github.com/archive")
		case "codeload.github.com/archive":
			if r.Header.Get("Authorization") != "" {
				t.Fatal("forwarded credentials")
			}
			fixture.downloads++
			b = archive(t, fixture.files)
		default:
			t.Fatal("unexpected request")
		}
		res.Body = io.NopCloser(bytes.NewReader(b))
		return res, nil
	})
	return fixture
}

func TestPinnedDownloadAndPollGuards(t *testing.T) {
	root := t.TempDir()
	h, err := openHost(root, true, false)
	if err != nil {
		t.Fatal(err)
	}
	defer h.close()
	f := fakeGitHub(t, root)
	g := &GitHubSource{Repo: "one/project", Auto: true}
	sha, err := g.head(root)
	if err != nil || sha != f.sha || g.Branch != "release/v1" {
		t.Fatal(err)
	}
	if g.ID != 123 {
		t.Fatal("missing repository ID")
	}
	renamed := *g
	renamed.ID = 456
	renamed.Branch = ""
	if _, err = renamed.head(root); err == nil {
		t.Fatal("accepted repository ID change")
	}
	if err = g.download(root, t.TempDir(), sha); err != nil {
		t.Fatal(err)
	}
	a := Release{Spec: Spec{Name: "demo", GitHub: g, Domain: "demo.localhost", Static: "snapshot"}, ID: "base", Commit: sha}
	h.Sites[a.Name] = Site{Active: a}
	f.sha = strings.Repeat("b", 40)
	f.files = map[string]string{"../index.html": "fail"}
	h.applyUpdate(a.Name, "stale", f.sha, nil)
	h.applyUpdate(a.Name, a.ID, sha, nil)
	if f.downloads != 1 {
		t.Fatal("unexpected download")
	}
	f.unavailable = true
	h.applyUpdate(a.Name, a.ID, f.sha, nil)
	if h.Sites[a.Name].Blocked != "" {
		t.Fatal("rate limit blocked revision")
	}
	f.unavailable = false
	h.applyUpdate(a.Name, a.ID, f.sha, nil)
	h.applyUpdate(a.Name, a.ID, f.sha, nil)
	snapshot, err := readHost(root)
	if err != nil || snapshot.Sites[a.Name].Blocked != f.sha || snapshot.Sites[a.Name].Active.Commit != sha || f.downloads != 2 {
		t.Fatal("failed revision not isolated", err)
	}
	if h.setAuto(a.Name, "stale", false) == nil || h.setAuto(a.Name, a.ID, false) != nil {
		t.Fatal("auto setting")
	}
	h.applyUpdate(a.Name, a.ID, f.sha, nil)
	if f.downloads != 2 || len(history(root)) != 2 || history(root)[0].Error == "" {
		t.Fatal("paused or activity guard failed")
	}
	raw, _ := json.Marshal(h.State)
	if bytes.Contains(raw, []byte("github.token")) {
		t.Fatal("credential reference in state")
	}
}

// Run on a disposable local Docker host. GitHub responses are fixtures,
// but the gateway, image builds, HTTP probes and rollbacks are real.
func TestDockerGitHub(t *testing.T) {
	if os.Getenv("ELEVEN_TEST_DOCKER") != "1" {
		t.Skip("set ELEVEN_TEST_DOCKER=1 to run")
	}
	root := t.TempDir()
	t.Setenv("ELEVEN_PORT", "11891")
	h, err := openHost(root, true, false)
	if err != nil {
		t.Fatal(err)
	}
	prefix := h.Prefix
	defer func() {
		h := Host{State: State{Prefix: prefix}}
		for _, n := range strings.Fields(query("ps", "-a", "--format", "{{.Names}}")) {
			if strings.HasPrefix(n, h.Prefix+"-") {
				docker("rm", "-fv", n)
			}
		}
		docker("network", "rm", h.net("demo"), h.gateway())
		docker("volume", "rm", h.gateway()+"-certs")
	}()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(h.init())
	f := fakeGitHub(t, root)
	spec := Spec{Name: "demo", Domain: "demo.localhost", GitHub: &GitHubSource{Repo: "one/project", Auto: true}}
	must(h.deploy(spec, ""))
	first := h.Sites["demo"].Active
	h.close()
	p := panel{root: root}
	p.poll()
	if f.downloads != 1 {
		t.Fatal("redeployed identical SHA")
	}
	f.sha = strings.Repeat("b", 40)
	f.files["index.html"] = "second"
	p.poll()
	h, err = openHost(root, false, false)
	must(err)
	defer h.close()
	if !h.Sites["demo"].Active.GitHub.Private || h.Sites["demo"].Active.Commit != f.sha || h.Sites["demo"].Previous.ID != first.ID {
		t.Fatal("auto deploy failed", history(root))
	}
	must(h.rollback("demo"))
	if h.Sites["demo"].Active.ID != first.ID || h.Sites["demo"].Active.GitHub.Auto {
		t.Fatal("rollback did not pause updates")
	}
	f.files = map[string]string{"Dockerfile": `FROM caddy:2 AS base
FROM scratch
COPY --from=base / /
COPY index.html /srv/
EXPOSE 8080
CMD ["sh","-c","echo ready $MARKER >&2; exec caddy file-server --listen :8080 --root /srv"]
`, "index.html": "dockerfile"}
	h.build = &p.build
	secret := randomID(16)
	must(h.deployWithEnv(spec, "MARKER="+secret))
	live := h.Sites["demo"].Active
	if live.GitHub.Build != "dockerfile" || live.Port != 8080 {
		t.Fatal("Dockerfile detection")
	}
	if p.build.text("demo", "") == "" || query("exec", h.app(live), "printenv", "MARKER") != secret {
		t.Fatal("missing build output or environment")
	}
	logs, err := h.appLogs(t.Context(), "demo")
	must(err)
	if logs == "" || strings.Contains(logs, secret) {
		t.Fatal("application output missing or unsafe")
	}
	spec.EnvFile = live.EnvFile
	must(h.deployWithEnv(spec, "MARKER=changed"))
	must(h.rollback("demo"))
	if h.Sites["demo"].Active.EnvFile != live.EnvFile || query("exec", h.app(live), "printenv", "MARKER") != secret {
		t.Fatal("rollback lost runtime variables")
	}
	spec.Port = 8080
	f.files["Dockerfile"] = `FROM caddy:2
COPY index.html /srv/
CMD ["sh","-c","(sleep 2; rm /srv/index.html) & exec caddy file-server --listen :8080 --root /srv"]
`
	if err := h.deploy(spec, ""); err == nil || !strings.Contains(err.Error(), "after switching") || h.Sites["demo"].Active.ID != live.ID || !h.routed(live) {
		t.Fatal("traffic was not restored", err)
	}
	f.files = map[string]string{"package.json": `{"scripts":{"build":"mkdir dist && echo npm > dist/index.html"}}`, "package-lock.json": `{"lockfileVersion":3,"packages":{"":{}}}`}
	must(h.deployWithEnv(spec, "-MARKER"))
	a := h.Sites["demo"].Active
	if a.GitHub.Build != "npm" || !h.routed(a) {
		t.Fatal("npm build failed")
	}
}

func TestStaleAutoAndBackupLock(t *testing.T) {
	root := t.TempDir()
	h, err := openHost(root, true, false)
	if err != nil {
		t.Fatal(err)
	}
	h.Sites["demo"] = Site{Active: Release{Spec: Spec{Name: "demo", GitHub: &GitHubSource{Repo: "one/project"}}, ID: "a"}}
	if err = writeFile(h.file(), h.config()); err != nil {
		t.Fatal(err)
	}
	queued := make(chan error, 1)
	go func() {
		next, err := lockHost(root, false, false, true)
		if err == nil {
			next.close()
		}
		queued <- err
	}()
	select {
	case <-queued:
		t.Fatal("queued backup did not wait for lock")
	case <-time.After(50 * time.Millisecond):
	}
	h.close()
	select {
	case err := <-queued:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("backup stuck")
	}
	origin := "http://" + panelAddr
	token := randomID(8)
	p := panel{root: root, sessions: map[string]session{token: {Until: time.Now().Add(time.Minute)}}}
	for _, action := range []string{"deploy", "auto"} {
		body := url.Values{"name": {"demo"}, "base": {"a"}, "baseAuto": {"true"}, "auto": {"on"}}
		req := httptest.NewRequest("POST", origin+"/api/"+action, strings.NewReader(body.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("Origin", origin)
		req.Header.Set("X-11Deploy", "1")
		req.Header.Set("Authorization", "Bearer "+token)
		rec := httptest.NewRecorder()
		p.ServeHTTP(rec, req)
		if rec.Code != 409 {
			t.Fatal("accepted stale auto setting", action)
		}
	}
}
