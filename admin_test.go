package main

import (
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestPanelAccess(t *testing.T) {
	root := t.TempDir()
	h, err := openHost(root, true, true)
	if err != nil {
		t.Fatal(err)
	}
	defer h.close()
	h.PanelDomain = "panel.example.com"
	h.AdminID = randomID(16)
	if !strings.Contains(string(h.config()), "panel.example.com {\n  reverse_proxy unix//etc/caddy/panel.sock") {
		t.Fatal("missing dedicated route")
	}
	if h.validate(&Spec{Name: "site", Domain: h.PanelDomain, Static: "."}) == nil {
		t.Fatal("allowed reserved host")
	}
	h.Sites["site"] = Site{Active: Release{Spec: Spec{Domain: "site.example.com"}}}
	for _, domain := range []string{"site.example.com", "not a domain", "localhost", "127.0.0.1"} {
		if h.validateDomain("", domain) == nil {
			t.Fatal("accepted invalid or occupied panel host")
		}
	}
	if err = writeFile(h.file(), h.config()); err != nil {
		t.Fatal(err)
	}
	a := administrator{Name: "tester", ID: h.AdminID, Salt: randomID(16)}
	password := randomID(24)
	a.Hash = a.digest([]byte(password))
	if err = a.save(root); err != nil {
		t.Fatal(err)
	}
	if st, err := os.Stat(adminPath(root, a.ID)); err != nil || st.Mode().Perm() != 0600 {
		t.Fatal("admin state must be private")
	}
	p := panel{root: root, sessions: map[string]session{}}
	ln, err := p.listenGateway()
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	if st, err := os.Stat(ln.Addr().String()); err != nil || st.Mode().Perm() != 0600 {
		t.Fatal("insecure socket")
	}
	post := func(path, body, token, origin string, code int) map[string]any {
		r := httptest.NewRequest("POST", "https://"+h.PanelDomain+"/api/"+path, strings.NewReader(body))
		r.Header.Set("X-11Deploy", "1")
		r.Header.Set("Origin", origin)
		r.Header.Set("X-Forwarded-Proto", "https")
		r.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		if origin == "http://"+panelAddr {
			r.Host = panelAddr
			p.ServeHTTP(w, r)
		} else {
			p.gatewayHTTP(w, r)
		}
		if w.Code != code {
			t.Fatalf("%s: got %d, want %d", path, w.Code, code)
		}
		var data map[string]any
		json.Unmarshal(w.Body.Bytes(), &data)
		return data
	}
	direct, local := "https://"+h.PanelDomain, "http://"+panelAddr
	raw, _ := json.Marshal(map[string]string{"username": a.Name, "password": password})
	post("login", string(raw), "", "https://other.example.com", 403)
	post("pair", "", "", direct, 404)
	post("metrics", "", "", direct, 401)
	post("login", "{}", "", direct, 403)
	id := post("login", string(raw), "", direct, 200)["id"].(string)
	post("metrics", "", id, direct, 200)
	post("metrics", "", id, local, 401)
	post("passkey/enroll", string(raw), "", direct, 401)
	post("passkey/enroll", "{}", id, direct, 403)
	start := post("passkey/enroll", string(raw), id, direct, 200)
	if start["options"].(map[string]any)["publicKey"].(map[string]any)["timeout"] != float64(120000) {
		t.Fatal("browser timeout differs from server")
	}
	req := start["request"].(string)
	post("passkey/finish", `{"request":"`+req+`"}`, "", direct, 403)
	if len(p.login.challenges) != 0 {
		t.Fatal("challenge survived use")
	}
	post("passkey/begin", "", "", direct, 200)
	post("passkey/remove", string(raw), id, direct, 200)
	if len(p.login.challenges) != 0 {
		t.Fatal("challenge survived revocation")
	}
	post("logout", "", id, direct, 200)
	post("metrics", "", id, direct, 401)
	for i := 0; i < 32; i++ {
		p.sessions[randomID(32)] = session{AdminID: a.ID, Until: time.Now().Add(time.Hour)}
	}
	post("pair", "", "", local, 200)
	h.AdminID = randomID(16)
	if err = writeFile(h.file(), h.config()); err != nil {
		t.Fatal(err)
	}
	post("metrics", "", id, direct, 401)
	if p.sessionCount(a.ID) != 0 || p.sessionCount("") != 1 {
		t.Fatal("reset did not isolate sessions")
	}
	a.ID = h.AdminID
	if err = a.save(root); err != nil {
		t.Fatal(err)
	}
	post("login", string(raw), "", direct, 200)
	for i := 0; i < 6; i++ {
		post("login", "{}", "", direct, 403)
	}
	post("login", string(raw), "", direct, 429)
	post("pair", "", "", local, 200)
}

func TestServerMetrics(t *testing.T) {
	root := t.TempDir()
	var s hostSamples
	start := time.Now()
	if m := s.collect(root, root, start); m.CPU != nil || m.Memory != nil || m.Uptime != nil || m.PanelRSS != nil || m.Disk == nil {
		t.Fatal("missing proc data should be unavailable")
	}
	if err := os.Mkdir(filepath.Join(root, "self"), 0700); err != nil {
		t.Fatal(err)
	}
	write := func(path, data string) {
		if err := os.WriteFile(filepath.Join(root, path), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("meminfo", "MemTotal: 2000 kB\nMemAvailable: 750 kB\n")
	write("self/status", "VmRSS: 10300 kB")
	write("uptime", "7200.50 0.1")
	write("loadavg", "0.30 0.20 0.10")
	write("stat", "cpu 5 0 5 90 0 0 0 0 0 0")
	if s.collect(root, root, start).CPU != nil {
		t.Fatal("first sample has no interval")
	}
	write("stat", "cpu 15 0 15 160 10 0 0 0 5 5")
	m := s.collect(root, root, start.Add(5*time.Second))
	if *m.CPU != 20 || m.Memory.Used != 1250*1024 || *m.PanelRSS != 10300*1024 || *m.Uptime != 7200.5 || *m.Load != 0.3 {
		t.Fatal("incorrect host counters")
	}
}

func TestAdminOffRevokesWhenGatewayIsUnavailable(t *testing.T) {
	root := t.TempDir()
	h, err := openHost(root, true, true)
	if err != nil {
		t.Fatal(err)
	}
	defer h.close()
	h.AdminID = randomID(16)
	h.PanelDomain = "panel.example.com"
	if err = writeFile(h.file(), h.config()); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", t.TempDir())
	if err = h.setupAdmin([]string{"off"}); err == nil {
		t.Fatal("missing gateway failure")
	}
	current, err := readHost(root)
	if err != nil || current.AdminID != "" || current.PanelDomain != "" {
		t.Fatal("access restored during gateway failure")
	}
}
