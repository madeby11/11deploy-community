package main

import (
	"archive/zip"
	"bytes"
	"compress/gzip"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

//go:embed web
var assets embed.FS

type panelFile struct {
	name, mime string
	gzip       func() []byte
}

// Only immutable UI files are compressed. API responses stay separate.
func uiFile(name, mime string) panelFile {
	return panelFile{name, mime, sync.OnceValue(func() []byte {
		src, err := assets.ReadFile("web/" + name)
		if err != nil {
			panic(err)
		}
		var buf bytes.Buffer
		gz := gzip.NewWriter(&buf)
		gz.Write(src)
		gz.Close()
		return buf.Bytes()
	})}
}

var panelFiles = map[string]panelFile{
	"/openapi.json":   uiFile("openapi.json", "application/json"),
	"/docs/":          uiFile("docs/index.html", "text/html; charset=utf-8"),
	"/api-reference/": uiFile("api-reference/index.html", "text/html; charset=utf-8"),
	"/guide.css":      uiFile("guide.css", "text/css; charset=utf-8"),
	"/guide.js":       uiFile("guide.js", "text/javascript; charset=utf-8"),
	"/":               uiFile("index.html", "text/html; charset=utf-8"),
	"/server.svg":     uiFile("server.svg", "image/svg+xml"),
	"/app.css":        uiFile("app.css", "text/css; charset=utf-8"),
	"/app.js":         uiFile("app.js", "text/javascript; charset=utf-8"),
	"/mark.svg":       uiFile("mark.svg", "image/svg+xml"),
}

func acceptsGzip(header string) bool {
	for _, enc := range strings.Split(header, ",") {
		name, params, ok := strings.Cut(enc, ";")
		if !strings.EqualFold(strings.TrimSpace(name), "gzip") {
			continue
		}
		if !ok {
			return true
		}
		key, val, _ := strings.Cut(params, "=")
		q, err := strconv.ParseFloat(strings.TrimSpace(val), 64)
		return strings.EqualFold(strings.TrimSpace(key), "q") && err == nil && q > 0 && q <= 1
	}
	return false
}

type session struct {
	Setup   registration
	AdminID string
	Code    string
	Until   time.Time
}
type panel struct {
	wake        chan struct{}
	pendingPush map[watchedBranch]bool
	login       loginState
	build       logTail
	samples     hostSamples
	root        string
	mu          sync.Mutex
	sessions    map[string]session
	job         string
}

func (p *panel) progress(name, stage string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.job = stage
	if name != "" {
		p.job = name + " · " + stage
	}
}
func (p *panel) current() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.job
}
func serve(root string) error {
	// Startup only reads the atomic snapshot. A concurrent CLI deployment
	// must not keep the panel from starting.
	h, err := readHost(root)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return errors.New("run 11deploy init first")
		}
		return err
	}
	p := &panel{wake: make(chan struct{}, 1), root: root, sessions: make(map[string]session)}
	local, err := net.Listen("tcp", panelAddr)
	if err != nil {
		return err
	}
	defer local.Close()
	server := func(handler http.Handler) *http.Server {
		return &http.Server{Handler: handler, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 2 * time.Minute, IdleTimeout: time.Minute, MaxHeaderBytes: 16384}
	}
	fmt.Println("11Deploy panel at http://" + panelAddr)
	done := make(chan struct{})
	defer close(done)
	go func() {
		ticker := time.NewTicker(pollEvery)
		defer ticker.Stop()
		for {
			select {
			case <-p.wake:
				p.mu.Lock()
				queued := p.pendingPush
				p.pendingPush = nil
				p.mu.Unlock()
				if len(queued) != 0 {
					p.pollBranches(queued)
				}
			case <-ticker.C:
				p.poll()
			case <-done:
				return
			}
		}
	}()
	result := make(chan error, 2)
	go func() { result <- server(p).Serve(local) }()
	if h.Public {
		if gateway, err := p.listenGateway(); err == nil {
			defer gateway.Close()
			go func() { result <- server(http.HandlerFunc(p.gatewayHTTP)).Serve(gateway) }()
		} else {
			fmt.Fprintln(os.Stderr, "HTTPS panel socket unavailable. SSH access remains available.", err)
		}
	}
	return <-result
}
func respond(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(v)
}

// Caller holds p.mu. Keep the loopback recovery path independent.
func (p *panel) sessionCount(id string) int {
	n := 0
	for _, s := range p.sessions {
		if s.AdminID == id {
			n++
		}
	}
	return n
}
func (p *panel) authorized(w http.ResponseWriter, r *http.Request, adminID string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	now := time.Now()
	for key, s := range p.sessions {
		if now.After(s.Until) || adminID != "" && s.AdminID != "" && s.AdminID != adminID {
			if s.Code != "" {
				path := filepath.Join(p.root, "pair-"+s.Code)
				os.Remove(path)
				os.Remove(path + ".ok")
			}
			delete(p.sessions, key)
		}
	}
	if r.URL.Path == "/api/pair" {
		if p.sessionCount("") >= 32 {
			http.Error(w, "Too many requests. Try again later.", 429)
			return false
		}
		code := randomID(4)
		token := randomID(32)
		f, err := os.OpenFile(filepath.Join(p.root, "pair-"+code), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if err != nil {
			http.Error(w, "Pairing unavailable", 503)
			return false
		}
		f.Close()
		p.sessions[token] = session{Code: code, Until: now.Add(3 * time.Minute)}
		respond(w, map[string]string{"code": code, "id": token})
		return false
	}
	if adminID != "" {
		switch r.URL.Path {
		case "/api/login", "/api/passkey/begin", "/api/passkey/finish":
			return true
		}
	}
	key := bearer(r)
	s, ok := p.sessions[key]
	ok = ok && s.AdminID == adminID
	if ok && s.Code != "" {
		err := os.Remove(filepath.Join(p.root, "pair-"+s.Code+".ok"))
		if err != nil {
			http.Error(w, "Waiting for terminal approval", 403)
			return false
		}
		p.sessions[key] = session{Until: now.Add(8 * time.Hour)}
	}
	if !ok {
		http.Error(w, "Session expired", 401)
		return false
	}
	if r.URL.Path == "/api/logout" {
		delete(p.sessions, key)
		respond(w, true)
		return false
	}
	return true
}
func (p *panel) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	p.handle(w, r, "")
}
func (p *panel) handle(w http.ResponseWriter, r *http.Request, adminID string) {
	origin := "http://" + panelAddr
	if adminID != "" {
		origin = "https://" + r.Host
	}
	w.Header().Set("Content-Security-Policy", "default-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'self' https://github.com")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	if adminID == "" && r.Host != panelAddr {
		http.Error(w, "Invalid host", 403)
		return
	}
	if r.Method == "GET" {
		if r.URL.Path == "/docs" || r.URL.Path == "/api-reference" {
			http.Redirect(w, r, r.URL.Path+"/", http.StatusMovedPermanently)
			return
		}
		if r.URL.Path == "/healthz" {
			h, err := readHost(p.root)
			if err != nil || !running(h.gateway()) {
				http.Error(w, "not ready", http.StatusServiceUnavailable)
				return
			}
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			fmt.Fprintln(w, version)
			return
		}
		asset, ok := panelFiles[r.URL.Path]
		if !ok {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", asset.mime)
		w.Header().Set("Vary", "Accept-Encoding")
		if asset.gzip != nil && acceptsGzip(r.Header.Get("Accept-Encoding")) && r.Header.Get("Range") == "" {
			w.Header().Set("Content-Encoding", "gzip")
			http.ServeContent(w, r, asset.name, time.Time{}, bytes.NewReader(asset.gzip()))
		} else {
			http.ServeFileFS(w, r, assets, "web/"+asset.name)
		}
		return
	}
	if r.Method != "POST" || r.Header.Get("Origin") != origin || r.Header.Get("X-11Deploy") != "1" {
		http.Error(w, "Invalid origin", 403)
		return
	}
	if !p.authorized(w, r, adminID) {
		return
	}
	if adminID != "" && (r.URL.Path == "/api/login" || strings.HasPrefix(r.URL.Path, "/api/passkey/")) {
		p.adminAction(w, r, adminID)
		return
	}
	if r.URL.Path == "/api/logs" {
		p.logs(w, r)
		return
	}
	if r.URL.Path == "/api/metrics" {
		respond(w, p.samples.snapshot(p.root))
		return
	}
	if strings.HasPrefix(r.URL.Path, "/api/github/") {
		p.githubAction(w, r)
		return
	}
	if r.URL.Path == "/api/updates" {
		p.updateSettings(w, r)
		return
	}
	if r.URL.Path == "/api/progress" {
		respond(w, p.current())
		return
	}
	if r.URL.Path == "/api/status" {
		h, err := readHost(p.root)
		if err != nil {
			http.Error(w, "Could not read gateway state", 503)
			return
		}
		data := h.status()
		data["version"] = version
		data["job"] = p.current()
		data["githubAccess"] = githubAccess(p.root)
		if data["githubAccess"] == "panel" {
			if saved, err := savedConnection(p.root); err == nil {
				data["githubVersion"] = saved.Version
				if saved.App != nil {
					data["githubApp"] = saved.App.Slug
				}
			}
		}
		data["activity"] = history(p.root)
		respond(w, data)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 32<<20)
	if strings.HasPrefix(r.Header.Get("Content-Type"), "multipart/") {
		if err := r.ParseMultipartForm(4 << 20); err != nil {
			http.Error(w, "Invalid upload or file larger than 32 MiB", 400)
			return
		}
		defer r.MultipartForm.RemoveAll()
	}
	h, err := openHost(p.root, false, false)
	if err != nil {
		http.Error(w, err.Error(), 409)
		return
	}
	defer h.close()
	h.progress = p.progress
	h.build = &p.build
	defer p.progress("", "")
	name := r.PostFormValue("name")
	if run := r.PostFormValue("run"); len(run) <= 64 {
		h.buildRun = run
	}
	if a := h.Sites[name].Active; a.GitHub != nil && (r.URL.Path == "/api/deploy" || r.URL.Path == "/api/auto") && r.PostFormValue("baseAuto") != strconv.FormatBool(a.GitHub.Auto) {
		http.Error(w, "auto deploy changed, refresh before editing", 409)
		return
	}
	switch r.URL.Path {
	case "/api/domains":
		err = h.setDomain(r.PostFormValue("base"), r.PostFormValue("suffix"))
	case "/api/auto":
		err = h.setAuto(name, r.PostFormValue("base"), r.PostFormValue("auto") == "on")
	case "/api/redeploy":
		a := h.Sites[name].Active
		if a.GitHub == nil || a.ID != r.PostFormValue("base") {
			err = errors.New("site changed, refresh before deploying")
		} else {
			s := a.Spec
			s.Static, s.Image = "", ""
			err = h.deploy(s, "")
		}
	case "/api/backup":
		_, err = h.backup(name)
	case "/api/rollback":
		site := h.Sites[name]
		if site.Previous == nil || site.Active.ID != r.PostFormValue("base") || site.Previous.ID != r.PostFormValue("previous") {
			err = errors.New("site changed, refresh before rolling back")
		} else {
			err = h.rollback(name)
		}
	case "/api/deploy":
		err = h.upload(r)
	default:
		http.NotFound(w, r)
		return
	}
	if err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	respond(w, true)
}

type summary struct {
	Variables                                      []string
	ExternalEnv                                    bool
	GitHub                                         *GitHubSource
	Commit, PreviousCommit, Blocked                string
	Name, Domain, Image, Health, Release, Previous string
	Port                                           int
	Healthy, Data, Postgres                        bool
	Created                                        time.Time
	Backups                                        []time.Time
}

func (h *Host) status() map[string]any {
	rows := []summary{}
	for _, name := range h.names() {
		s := h.Sites[name]
		a := s.Active
		row := summary{GitHub: a.GitHub, Commit: a.Commit, Blocked: s.Blocked, Name: name, Domain: a.Domain, Image: a.Image, Health: a.Health, Release: a.ID, Port: a.Port, Created: a.Created, Healthy: h.probe(a), Data: a.Data, Postgres: a.Postgres, Backups: []time.Time{}}
		values, err := h.environment(a.Spec)
		row.ExternalEnv = err != nil
		row.Variables = slices.AppendSeq([]string{}, maps.Keys(values))
		slices.Sort(row.Variables)
		if s.Previous != nil {
			row.Previous = s.Previous.ID
			row.PreviousCommit = s.Previous.Commit
		}
		entries, _ := os.ReadDir(filepath.Join(h.Root, "backups", name))
		for _, e := range entries {
			if t, err := time.Parse("20060102T150405.000000000Z", e.Name()); e.IsDir() && err == nil {
				row.Backups = append(row.Backups, t)
			}
		}
		rows = append(rows, row)
	}
	return map[string]any{"domainSuffix": h.domainSuffix(), "sites": rows, "public": h.Public, "gateway": running(h.gateway()), "port": h.LocalPort}
}
func (h *Host) upload(r *http.Request) error {
	get := r.PostFormValue
	port, _ := strconv.Atoi(get("port"))
	s := Spec{Name: get("name"), Domain: get("domain"), Image: get("image"), Port: port, Health: get("health")}
	old, exists := h.Sites[s.Name]
	if s.Domain == "" {
		if exists {
			s.Domain = old.Active.Domain
		} else if suffix := h.domainSuffix(); suffix != "" {
			s.Domain = s.Name + "." + suffix
		}
	}
	if exists {
		if old.Active.ID != get("base") {
			return errors.New("site changed, refresh before deploying")
		}
		s.EnvFile = old.Active.EnvFile
		s.Data = old.Active.Data
		s.Postgres = old.Active.Postgres
	} else if get("base") != "" {
		return errors.New("site no longer exists")
	}
	if get("type") == "github" {
		s.Image = ""
		var expected int64
		if get("repoID") != "" {
			var err error
			expected, err = strconv.ParseInt(get("repoID"), 10, 64)
			if err != nil || expected <= 0 {
				return errors.New("invalid repository selection")
			}
		}
		s.GitHub = &GitHubSource{expectedID: expected, Repo: get("repo"), Branch: get("branch"), Directory: get("directory"), Build: get("build"), Output: get("output"), Auto: get("auto") == "on"}
	} else if get("type") == "static" {
		s.Image = ""
		dir, err := os.MkdirTemp(h.Root, ".upload-")
		if err != nil {
			return err
		}
		defer os.RemoveAll(dir)
		f, info, err := r.FormFile("file")
		if err != nil {
			return errors.New("choose an HTML or ZIP file")
		}
		defer f.Close()
		if strings.HasSuffix(strings.ToLower(info.Filename), ".html") {
			b, err := io.ReadAll(f)
			if err != nil {
				return err
			}
			if err = os.WriteFile(filepath.Join(dir, "index.html"), b, 0600); err != nil {
				return err
			}
		} else {
			z, err := zip.NewReader(f, info.Size)
			if err != nil {
				return errors.New("invalid ZIP file")
			}
			if err = unpack(dir, z); err != nil {
				return err
			}
		}
		s.Static = dir
	}
	return h.deployWithEnv(s, get("environment"))
}
func unpack(dir string, z *zip.Reader) error {
	if len(z.File) > 5000 {
		return errors.New("too many ZIP entries")
	}
	left := int64(128 << 20)
	for _, f := range z.File {
		if !filepath.IsLocal(f.Name) || strings.Contains(f.Name, "\\") {
			return errors.New("invalid ZIP path")
		}
		if f.FileInfo().IsDir() {
			continue
		}
		if !f.Mode().IsRegular() {
			return errors.New("only regular files are allowed")
		}
		path := filepath.Join(dir, f.Name)
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			return err
		}
		src, err := f.Open()
		if err != nil {
			return err
		}
		dst, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if err != nil {
			src.Close()
			return err
		}
		n, err := io.Copy(dst, io.LimitReader(src, left+1))
		err = errors.Join(err, dst.Close(), src.Close())
		if err != nil {
			return err
		}
		left -= n
		if left < 0 {
			return errors.New("uncompressed folder exceeds 128 MiB")
		}
	}
	return nil
}
