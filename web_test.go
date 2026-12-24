package main

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"io"
	"net/http/httptest"
	"os"
	"regexp"
	"testing"
)

func TestPanelAssets(t *testing.T) {
	p := new(panel)
	for path, file := range panelFiles {
		src, err := assets.ReadFile("web/" + file.name)
		if err != nil {
			t.Fatal(err)
		}
		for encoding, acceptsCompression := range map[string]bool{"": false, "br": false, "gzip;q=0, br": false, "br, gzip, deflate": true, "GZIP; q=0.7": true} {
			wantGzip := acceptsCompression && file.mime != "image/webp"
			r := httptest.NewRequest("GET", "http://"+panelAddr+path, nil)
			r.Header.Set("Accept-Encoding", encoding)
			w := httptest.NewRecorder()
			p.ServeHTTP(w, r)
			if w.Code != 200 || w.Header().Get("Vary") != "Accept-Encoding" || w.Header().Get("Content-Type") != file.mime || (w.Header().Get("Content-Encoding") == "gzip") != wantGzip {
				t.Fatalf("%s (%q): %d %v", path, encoding, w.Code, w.Header())
			}
			got := w.Body.Bytes()
			if wantGzip {
				z, err := gzip.NewReader(bytes.NewReader(got))
				if err != nil {
					t.Fatal(err)
				}
				got, err = io.ReadAll(z)
				z.Close()
				if err != nil {
					t.Fatal(err)
				}
			}
			if !bytes.Equal(src, got) {
				t.Fatalf("%s (%q) changed in transit", path, encoding)
			}
		}
	}
}

func TestGuideRoutesAndSettingsAccess(t *testing.T) {
	p := &panel{root: t.TempDir()}
	for _, path := range []string{"/docs", "/api-reference"} {
		r := httptest.NewRequest("GET", "http://"+panelAddr+path, nil)
		w := httptest.NewRecorder()
		p.ServeHTTP(w, r)
		if w.Code != 301 || w.Header().Get("Location") != path+"/" {
			t.Fatalf("%s: %d %s", path, w.Code, w.Header().Get("Location"))
		}
	}
	for _, want := range []int{403, 401} {
		r := httptest.NewRequest("POST", "http://"+panelAddr+"/api/updates", nil)
		if want == 401 {
			r.Header.Set("Origin", "http://"+panelAddr)
			r.Header.Set("X-11Deploy", "1")
		}
		w := httptest.NewRecorder()
		p.ServeHTTP(w, r)
		if w.Code != want {
			t.Fatalf("settings: got %d, want %d", w.Code, want)
		}
	}
}

func TestOpenAPIRoutes(t *testing.T) {
	raw, err := assets.ReadFile("web/openapi.json")
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Paths map[string]map[string]struct {
			OperationID string
			Security    []map[string][]string
		}
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	// Every handler route has an explicit path literal in these files.
	want := map[string]bool{}
	for _, file := range []string{"web.go", "connections.go", "admin.go"} {
		src, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range regexp.MustCompile(`"(/api/[a-z/]*[a-z]|/healthz)"`).FindAllSubmatch(src, -1) {
			want[string(m[1])] = true
		}
	}
	for path, methods := range doc.Paths {
		method := "post"
		if path == "/healthz" {
			method = "get"
		}
		op := methods[method]
		if !want[path] || len(methods) != 1 || op.OperationID == "" {
			t.Errorf("unexpected operation %s %s", method, path)
		}
		protected := path != "/healthz" && path != "/api/pair" && path != "/api/login" && path != "/api/passkey/begin" && path != "/api/passkey/finish"
		if protected != (len(op.Security) > 0) {
			t.Errorf("wrong session requirement for %s", path)
		}
		delete(want, path)
	}
	if len(want) > 0 {
		t.Errorf("missing routes: %v", want)
	}
}
