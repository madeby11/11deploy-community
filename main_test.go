package main

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSpec(t *testing.T) {
	h := Host{State: State{Sites: map[string]Site{"alpha": {Active: Release{Spec: Spec{Domain: "alpha.localhost"}}}}}}
	for _, s := range []Spec{
		{Name: "../escape", Domain: "localhost", Static: "."},
		{Name: "a", Domain: "alpha.localhost", Static: "."},
		{Name: "a", Domain: "host.localhost\n:99", Static: "."},
		{Name: "a", Domain: "example.org", Static: "."},
		{Name: "a", Domain: "localhost", Image: "--privileged", Port: 80},
		{Name: "a", Domain: "localhost", Static: ".", Health: "/\r\nHost: bad"},
		{Name: "a", Domain: "localhost", Static: ".", Image: "test", Port: 80},
		{Name: "a", Domain: "localhost", Image: "test", Port: 80, Postgres: true},
		{Name: "alpha", Domain: "alpha.localhost", Image: "test", Port: 80, Data: true},
	} {
		if h.validate(&s) == nil {
			t.Errorf("accepted %+v", s)
		}
	}
	s := Spec{Name: "alpha", Domain: "alpha.localhost", Static: "public"}
	if err := h.validate(&s); err != nil || s.Port != 8080 || s.Health != "/" {
		t.Fatal(err)
	}
	h.Public = true
	if h.validate(&s) == nil {
		t.Fatal("public mode accepted local name")
	}
	s = Spec{Name: "beta", Domain: "beta.example.org", Image: "registry.example.org/site:v2", Port: 80}
	if err := h.validate(&s); err != nil {
		t.Fatal(err)
	}
}
func TestState(t *testing.T) {
	dir := t.TempDir()
	h, err := openHost(dir, true, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = openHost(dir, false, false); err == nil {
		t.Fatal("lock not held")
	}
	h.Sites["one"] = Site{Active: Release{Spec: Spec{Domain: "one.localhost", Port: 8080}, ID: "abc"}}
	if err = writeFile(h.file(), h.config()); err != nil {
		t.Fatal(err)
	}
	h.close()
	h, err = openHost(dir, false, false)
	if err != nil {
		t.Fatal(err)
	}
	defer h.close()
	if !bytes.Contains(h.config(), []byte("http://one.localhost {")) || h.Sites["one"].Active.ID != "abc" {
		t.Fatal("lost route")
	}
}
func TestPack(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"index.html", ".env", ".gitignore"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("test"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	var buf bytes.Buffer
	if err := pack(dir, &buf); err != nil {
		t.Fatal(err)
	}
	r := tar.NewReader(&buf)
	header, err := r.Next()
	if err != nil || header.Name != "index.html" {
		t.Fatal("missing index")
	}
	if _, err = r.Next(); err != io.EOF {
		t.Fatal("included private file")
	}
	if err = os.Symlink("index.html", filepath.Join(dir, "link")); err != nil {
		t.Fatal(err)
	}
	if pack(dir, io.Discard) == nil {
		t.Fatal("followed symlink")
	}
}
func TestZip(t *testing.T) {
	for _, path := range []string{"../escape", "/absolute", "folder/../../file", "index.html"} {
		var buf bytes.Buffer
		w := zip.NewWriter(&buf)
		if _, err := w.Create(path); err != nil {
			t.Fatal(err)
		}
		if err := w.Close(); err != nil {
			t.Fatal(err)
		}
		z, err := zip.NewReader(bytes.NewReader(buf.Bytes()), int64(buf.Len()))
		if err != nil {
			t.Fatal(err)
		}
		if (unpack(t.TempDir(), z) == nil) != (path == "index.html") {
			t.Error(path)
		}
	}
}
func TestAuthAndStaleRollback(t *testing.T) {
	root := t.TempDir()
	t.Setenv("ELEVEN_HOME", root)
	h, err := openHost(root, true, false)
	if err != nil {
		t.Fatal(err)
	}
	h.Sites["demo"] = Site{Active: Release{ID: "a"}, Previous: &Release{ID: "b"}}
	if err = writeFile(h.file(), h.config()); err != nil {
		t.Fatal(err)
	}
	h.close()
	p := panel{root: root, sessions: map[string]session{}}
	origin := "http://" + panelAddr
	req := func(path, from, token string) *httptest.ResponseRecorder {
		body := url.Values{"name": {"demo"}, "base": {"a"}, "previous": {"stale"}}
		r := httptest.NewRequest(http.MethodPost, origin+"/api/"+path, strings.NewReader(body.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		r.Header.Set("Origin", from)
		r.Header.Set("X-11Deploy", "1")
		r.Header.Set("Authorization", "Bearer "+token)
		rec := httptest.NewRecorder()
		p.ServeHTTP(rec, r)
		return rec
	}
	if req("pair", "http://other", "").Code != 403 || req("rollback", origin, "").Code != 401 {
		t.Fatal("accepted unauthorized browser")
	}
	var pending struct{ ID, Code string }
	if json.Unmarshal(req("pair", origin, "").Body.Bytes(), &pending) != nil || pending.ID == "" {
		t.Fatal("no pairing")
	}
	if req("rollback", origin, pending.ID).Code != 403 {
		t.Fatal("missing approval")
	}
	if err := run([]string{"approve", pending.Code}); err != nil {
		t.Fatal(err)
	}
	res := req("rollback", origin, pending.ID)
	if res.Code != 400 || !strings.Contains(res.Body.String(), "site changed") {
		t.Fatal("stale rollback accepted")
	}
	if req("logout", origin, pending.ID).Code != 200 || req("backup", origin, pending.ID).Code != 401 {
		t.Fatal("session survived logout")
	}
}
