package main

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestPrivateConnection(t *testing.T) {
	root := t.TempDir()
	h, err := openHost(root, true, false)
	if err != nil {
		t.Fatal(err)
	}
	h.close()
	sessionID, secret := randomID(16), randomID(24)
	p := panel{root: root, sessions: map[string]session{sessionID: {Until: time.Now().Add(time.Hour)}}}
	origin := "http://" + panelAddr
	call := func(action, session string, body map[string]any, status int) string {
		t.Helper()
		data, _ := json.Marshal(body)
		r := httptest.NewRequest("POST", origin+"/api/github/"+action, bytes.NewReader(data))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("X-11Deploy", "1")
		r.Header.Set("Origin", origin)
		r.Header.Set("Authorization", "Bearer "+session)
		rec := httptest.NewRecorder()
		p.ServeHTTP(rec, r)
		if rec.Code != status || strings.Contains(rec.Body.String(), secret) {
			t.Fatalf("%s unexpected or sensitive response (%d)", action, rec.Code)
		}
		return rec.Body.String()
	}
	original := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = original })
	calls := 0
	http.DefaultTransport = transportFunc(func(r *http.Request) (*http.Response, error) {
		calls++
		if r.URL.Host != "api.github.com" || r.Method != "GET" {
			t.Fatal("wrong request target")
		}
		res := &http.Response{StatusCode: 200, Request: r}
		var b string
		if r.Header.Get("Authorization") != "Bearer "+secret {
			res.StatusCode = 401
		} else {
			switch r.URL.Path {
			case "/user/repos":
				if r.URL.Query().Get("visibility") != "private" || r.URL.Query().Get("page") == "" {
					t.Fatal("missing filters")
				}
				b = `[{"id":123,"full_name":"one/project","private":true,"default_branch":"main","description":"skip-me"},{"id":9,"full_name":"one/public","private":false}]`
			case "/repos/one/project":
				b = `{"id":123,"private":true,"default_branch":"main"}`
			case "/repositories/123/git/ref/heads/main":
				b = `{"object":{"sha":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}}`
			default:
				t.Fatal("unexpected API call")
			}
		}
		res.Body = io.NopCloser(strings.NewReader(b))
		return res, nil
	})
	in := map[string]any{"token": secret}
	for _, action := range []string{"connect", "repos", "check", "disconnect"} {
		call(action, "", in, 401)
	}
	if calls != 0 {
		t.Fatal("unauthorized GitHub request")
	}
	call("connect", sessionID, map[string]any{"token": randomID(16)}, 400)
	if githubAccess(root) != "none" {
		t.Fatal("saved invalid token")
	}
	data := call("connect", sessionID, in, 200)
	if !strings.Contains(data, "one/project") || strings.Contains(data, "skip-me") || strings.Contains(data, "one/public") {
		t.Fatal("unexpected repository list")
	}
	f, err := os.Stat(filepath.Join(root, panelToken))
	if err != nil || f.Mode().Perm() != 0600 {
		t.Fatal("unprotected file")
	}
	call("repos", sessionID, map[string]any{"page": 2}, 200)
	call("repos", sessionID, map[string]any{"page": -1}, 400)
	call("connect", sessionID, in, 409)
	data = call("check", sessionID, map[string]any{"repo": "one/project"}, 200)
	if !strings.Contains(data, `"private":true`) || !strings.Contains(data, `"branch":"main"`) {
		t.Fatal("private access check")
	}
	h, err = openHost(root, false, false)
	if err != nil {
		t.Fatal(err)
	}
	if err = h.deploy(Spec{Name: "demo", Domain: "demo.localhost", GitHub: &GitHubSource{Repo: "one/project", expectedID: 999}}, ""); err == nil || !strings.Contains(err.Error(), "repository changed") {
		t.Fatal("stale selection accepted")
	}
	h.close()
	for _, file := range []string{h.file(), filepath.Join(root, "activity.json")} {
		b, err := os.ReadFile(file)
		if err != nil || bytes.Contains(b, []byte(secret)) {
			t.Fatal("unexpected state contents")
		}
	}
	saved, err := savedConnection(root)
	if err != nil {
		t.Fatal(err)
	}
	call("disconnect", sessionID, map[string]any{"version": saved.Version}, 200)
	call("connect", sessionID, in, 200)
	call("disconnect", sessionID, map[string]any{"version": saved.Version}, 409)
	saved, err = savedConnection(root)
	if err != nil {
		t.Fatal(err)
	}
	call("disconnect", sessionID, map[string]any{"version": saved.Version}, 200)
	if githubAccess(root) != "none" {
		t.Fatal("token retained")
	}
	call("repos", sessionID, map[string]any{"page": 1}, 400)
	if err = os.WriteFile(filepath.Join(root, "github.token"), []byte(secret), 0600); err != nil {
		t.Fatal(err)
	}
	call("connect", sessionID, in, 409)
	call("disconnect", sessionID, nil, 409)
	call("repos", sessionID, map[string]any{"page": 1}, 200)
}
