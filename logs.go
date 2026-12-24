package main

import (
	"context"
	"errors"
	"maps"
	"net/http"
	"os/exec"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
)

const tailSize = 64 << 10

// Keep complete lines only. Dropping the entire oversize line avoids
// exposing part of a value at a truncation boundary.
type logTail struct {
	mu        sync.Mutex
	site, run string
	lines     []string
	size      int
	pending   []byte
	skipping  bool
	mask      *strings.Replacer
}

var ansi = regexp.MustCompile("\x1b\\[[0-9;?]*[a-zA-Z]")
var sensitive = regexp.MustCompile(`(?i)(authorization|bearer|password|secret|token|api[_-]?key|cookie|database_url)["']?\s*[:= ].*|gh[pousr]_[a-zA-Z0-9_]+|github_pat_[a-zA-Z0-9_]+`)

func (t *logTail) reset(site, run string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.site, t.run = site, run
	t.lines = nil
	t.size = 0
	t.pending = nil
	t.skipping = false
}
func (t *logTail) line() {
	if !t.skipping {
		line := ansi.ReplaceAllString(strings.ToValidUTF8(string(t.pending), "�"), "")
		if t.mask != nil {
			line = t.mask.Replace(line)
		}
		line = sensitive.ReplaceAllString(line, "[hidden]") + "\n"
		if len(line) <= tailSize {
			t.lines = append(t.lines, line)
			t.size += len(line)
			for t.size > tailSize || len(t.lines) > 300 {
				t.size -= len(t.lines[0])
				t.lines[0] = ""
				t.lines = t.lines[1:]
			}
		}
	}
	t.pending = t.pending[:0]
	t.skipping = false
}
func (t *logTail) Write(b []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, v := range b {
		if v == '\n' || v == '\r' {
			t.line()
		} else if len(t.pending) >= 8192 {
			t.skipping = true
		} else {
			t.pending = append(t.pending, v)
		}
	}
	return len(b), nil
}
func (t *logTail) flush() {
	t.mu.Lock()
	defer t.mu.Unlock()
	if len(t.pending) > 0 {
		t.line()
	}
}
func (t *logTail) text(site, run string) string {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.site != site || run != "" && run != t.run {
		return ""
	}
	return strings.Join(t.lines, "")
}
func (h *Host) appLogs(ctx context.Context, name string) (string, error) {
	a := h.Sites[name].Active
	if a.ID == "" {
		return "", errors.New("unknown site")
	}
	values, err := h.environment(a.Spec)
	if err != nil {
		return "", errors.New("inspect logs on the host for externally managed environments")
	}
	// Prefer the longest match when two variables share a prefix.
	secrets := slices.SortedFunc(maps.Values(values), func(a, b string) int { return len(b) - len(a) })
	var pairs []string
	for _, v := range secrets {
		if v != "" {
			pairs = append(pairs, v, "[hidden]")
		}
	}
	tail := logTail{site: name, mask: strings.NewReplacer(pairs...)}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "docker", "logs", "--tail", "150", h.app(a))
	cmd.Stdout, cmd.Stderr = &tail, &tail
	if cmd.Run() != nil {
		return "", errors.New("could not read the running container logs")
	}
	tail.flush()
	return tail.text(name, ""), nil
}
func (p *panel) logs(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 1024)
	name, kind := r.PostFormValue("name"), r.PostFormValue("source")
	if !nameRE.MatchString(name) || (kind != "build" && kind != "app") {
		http.Error(w, "select a site and log source", 400)
		return
	}
	if kind == "build" {
		respond(w, p.build.text(name, r.PostFormValue("run")))
		return
	}
	h, err := readHost(p.root)
	if err != nil {
		http.Error(w, "could not read site state", 503)
		return
	}
	value, err := h.appLogs(r.Context(), name)
	if err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	respond(w, value)
}
