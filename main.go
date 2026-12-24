package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"
)

const (
	caddy     = "caddy@sha256:ba5419d52b77fc3e52d78418342ed27f009d9d36dbae790d12a5dfbbde1b4ab7"
	postgres  = "postgres@sha256:69bacad2d537e24ac7f3e54cf875c3f0c2e8a985a40db3f63d27ab777748cd67"
	panelAddr = "127.0.0.1:11911"
)

type Spec struct {
	editEnv  bool
	GitHub   *GitHubSource `json:"github,omitempty"`
	Name     string        `json:"name"`
	Domain   string        `json:"domain"`
	Static   string        `json:"static,omitempty"`
	Image    string        `json:"image,omitempty"`
	Port     int           `json:"port,omitempty"`
	Health   string        `json:"health,omitempty"`
	EnvFile  string        `json:"envFile,omitempty"`
	Postgres bool          `json:"postgres,omitempty"`
	Data     bool          `json:"data,omitempty"`
}
type Release struct {
	Spec
	ID      string
	Created time.Time
	ImageID string
	Commit  string `json:",omitempty"`
}
type Site struct {
	Blocked  string `json:",omitempty"`
	Active   Release
	Previous *Release
}
type State struct {
	PanelDomain string `json:",omitempty"`
	AdminID     string `json:",omitempty"`
	Prefix      string
	Public      bool
	LocalPort   int
	Sites       map[string]Site
}
type Host struct {
	State
	Root     string
	lock     *os.File
	progress func(string, string)
	build    *logTail
	buildRun string
}

func randomID(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b)
}

var (
	nameRE  = regexp.MustCompile(`^[a-z][a-z0-9-]{0,30}$`)
	labelRE = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)
	imageRE = regexp.MustCompile(`^[a-z0-9][a-zA-Z0-9._:/@-]{0,254}$`)
	pathRE  = regexp.MustCompile(`^/[A-Za-z0-9_./-]*$`)
)

func (h *Host) validate(s *Spec) error {
	if !nameRE.MatchString(s.Name) {
		return errors.New("use a lowercase site name starting with a letter, up to 31 characters")
	}
	if err := h.validateDomain(s.Name, s.Domain); err != nil {
		return err
	}
	if s.Domain == h.PanelDomain {
		return errors.New("domain reserved for the management panel")
	}
	d := s.Domain
	if old, ok := h.Sites[s.Name]; ok {
		a := old.Active
		if a.Postgres != s.Postgres || a.Data != s.Data || a.Domain != d || (a.EnvFile != s.EnvFile && !(s.editEnv && h.editable(a.Spec) && h.editable(*s))) {
			return errors.New("domain, credentials and persistent storage must match the existing site")
		}
	}
	if (s.Static == "") == (s.Image == "") {
		return errors.New("choose one static directory or one Docker image")
	}
	if s.Static != "" {
		if s.Data || s.Postgres || s.EnvFile != "" {
			return errors.New("static sites cannot use application storage or secrets")
		}
		s.Port = 8080
	} else if !imageRE.MatchString(s.Image) || s.Port < 1 || s.Port > 65535 {
		return errors.New("provide an image and an HTTP port from 1 to 65535")
	}
	if s.Health == "" {
		s.Health = "/"
	}
	if !pathRE.MatchString(s.Health) {
		return errors.New("health check must be a simple HTTP path")
	}
	if s.Postgres && s.EnvFile == "" {
		return errors.New("PostgreSQL requires a private envFile")
	}
	if s.EnvFile != "" {
		info, err := os.Stat(s.EnvFile)
		if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 || !filepath.IsAbs(s.EnvFile) {
			return errors.New("envFile must be an absolute path to a private file (0600)")
		}
	}
	return nil
}
func (h *Host) validateDomain(owner, d string) error {
	if len(d) > 253 || (d != "localhost" && !strings.Contains(d, ".")) {
		return errors.New("enter a valid hostname")
	}
	for _, part := range strings.Split(d, ".") {
		if !labelRE.MatchString(part) {
			return errors.New("invalid hostname label")
		}
	}
	if h.Public && (d == "localhost" || strings.HasSuffix(d, ".localhost") || strings.HasSuffix(d, ".test") || !regexp.MustCompile(`\.[a-z][a-z0-9-]+$`).MatchString(d)) {
		return errors.New("public mode requires a real DNS name")
	}
	if !h.Public && d != "localhost" && !strings.HasSuffix(d, ".localhost") && !strings.HasSuffix(d, ".test") {
		return errors.New("use localhost, *.localhost or *.test in local mode")
	}
	for name, site := range h.Sites {
		if name != owner && site.Active.Domain == d {
			return fmt.Errorf("domain already assigned to %s", name)
		}
	}
	return nil
}
func (h *Host) names() []string {
	var names []string
	for name := range h.Sites {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}
func writeFile(path string, b []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".new-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(b)
	if err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(f.Name(), path)
}
func (h *Host) config() []byte {
	state, _ := json.Marshal(h.State)
	var b bytes.Buffer
	fmt.Fprintf(&b, "# %s\n{\n  admin localhost:2019\n}\n", state)
	// A fallback keeps Caddy's HTTP listener available before the first site.
	b.WriteString(":80 {\n  respond 404\n}\n")
	if h.Public && h.PanelDomain != "" && h.AdminID != "" {
		fmt.Fprintf(&b, "%s {\n  reverse_proxy unix//etc/caddy/panel.sock\n}\n", h.PanelDomain)
	}
	for _, name := range h.names() {
		a := h.Sites[name].Active
		host := a.Domain
		if !h.Public {
			host = "http://" + host
		}
		fmt.Fprintf(&b, "%s {\n  encode zstd gzip\n  reverse_proxy %s:%d\n}\n", host, h.app(a), a.Port)
	}
	return b.Bytes()
}
func (h *Host) file() string { return filepath.Join(h.Root, "gateway", "Caddyfile") }
func (h *Host) close()       { h.lock.Close() }
func openHost(root string, init, public bool) (*Host, error) {
	return lockHost(root, init, public, false)
}
func lockHost(root string, init, public, wait bool) (*Host, error) {
	if err := os.MkdirAll(filepath.Join(root, "gateway"), 0700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(root, "lock"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	flags := syscall.LOCK_EX
	if !wait {
		flags |= syscall.LOCK_NB
	}
	if err = syscall.Flock(int(f.Fd()), flags); err != nil {
		f.Close()
		return nil, errors.New("another operation is running, retry shortly")
	}
	h := &Host{Root: root, lock: f}
	err = h.load()
	if errors.Is(err, os.ErrNotExist) && init {
		port := 11880
		if raw := os.Getenv("ELEVEN_PORT"); raw != "" {
			port, _ = strconv.Atoi(raw)
		}
		if port < 1024 || port > 65535 {
			h.close()
			return nil, errors.New("invalid ELEVEN_PORT")
		}
		h.State = State{Prefix: "d11-" + randomID(5), Public: public, LocalPort: port, Sites: map[string]Site{}}
		err = writeFile(h.file(), h.config())
	} else if err == nil {
		if init && public != h.Public {
			err = errors.New("cannot change gateway mode during reinitialization")
		}
	} else if errors.Is(err, os.ErrNotExist) {
		err = errors.New("run 11deploy init first")
	}
	if err != nil {
		h.close()
		return nil, err
	}
	return h, nil
}

func dockerIO(in io.Reader, out io.Writer, timeout time.Duration, args ...string) error {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "docker", args...)
	cmd.Stdin = in
	cmd.Stdout = out
	if args[0] == "build" {
		cmd.Stderr = out
		cmd.Env = append(os.Environ(), "BUILDKIT_PROGRESS=plain")
	}
	// Do not include Docker output or environment values in errors.
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return fmt.Errorf("docker %s timed out", args[0])
		}
		return fmt.Errorf("docker %s failed (%w)", args[0], err)
	}
	return nil
}
func docker(args ...string) error { return dockerIO(nil, nil, 5*time.Minute, args...) }
func query(args ...string) string {
	var out bytes.Buffer
	if dockerIO(nil, &out, 10*time.Second, args...) != nil {
		return ""
	}
	return strings.TrimSpace(out.String())
}
func (h *Host) gateway() string         { return h.Prefix + "-edge" }
func (h *Host) app(a Release) string    { return h.Prefix + "-app-" + a.ID }
func (h *Host) net(name string) string  { return h.Prefix + "-net-" + name }
func (h *Host) db(name string) string   { return h.Prefix + "-db-" + name }
func (h *Host) data(name string) string { return h.Prefix + "-files-" + name }
func running(name string) bool {
	return query("container", "inspect", "-f", "{{.State.Running}}", name) == "true"
}
func (h *Host) reload() error {
	return docker("exec", h.gateway(), "caddy", "reload", "--config", "/etc/caddy/Caddyfile", "--adapter", "caddyfile")
}
func (h *Host) connect(name string) error {
	n := h.net(name)
	if query("network", "inspect", "-f", "{{.Name}}", n) == "" {
		if err := docker("network", "create", n); err != nil {
			return err
		}
	}
	if query("container", "inspect", "-f", `{{with index .NetworkSettings.Networks "`+n+`"}}yes{{end}}`, h.gateway()) != "yes" {
		return docker("network", "connect", n, h.gateway())
	}
	return nil
}
func (h *Host) init() error {
	g := h.gateway()
	if query("container", "inspect", "-f", "{{.Name}}", g) == "" {
		if query("network", "inspect", "-f", "{{.Name}}", g) == "" {
			if err := docker("network", "create", g); err != nil {
				return err
			}
		}
		args := []string{"run", "-d", "--network", g, "--restart=unless-stopped", "--name", g, "-v", filepath.Join(h.Root, "gateway") + ":/etc/caddy:ro", "-v", g + "-certs:/data"}
		if h.Public {
			args = append(args, "-p", "80:80", "-p", "443:443", "-p", "443:443/udp")
		} else {
			args = append(args, "-p", fmt.Sprintf("127.0.0.1:%d:80", h.LocalPort))
		}
		if err := docker(append(args, caddy)...); err != nil {
			return err
		}
	} else if !running(g) {
		if err := docker("start", g); err != nil {
			return err
		}
	}
	for _, name := range h.names() {
		if err := h.connect(name); err != nil {
			return err
		}
	}
	for i := 0; i < 12; i++ {
		if h.reload() == nil {
			return nil
		}
		time.Sleep(300 * time.Millisecond)
	}
	return errors.New("gateway reload failed, check Docker and the Caddy container")
}

func (h *Host) load() error {
	b, err := os.ReadFile(h.file())
	if err != nil {
		return err
	}
	line, _, _ := bytes.Cut(b, []byte("\n"))
	if !bytes.HasPrefix(line, []byte("# ")) || json.Unmarshal(line[2:], &h.State) != nil || h.Prefix == "" || h.Sites == nil {
		return errors.New("invalid 11Deploy state")
	}

	return nil
}
func readHost(root string) (*Host, error) {
	h := &Host{Root: root}
	return h, h.load()
}
