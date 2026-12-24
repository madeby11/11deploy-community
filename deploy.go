package main

import (
	"archive/tar"
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// Copy only regular public files. No host metadata, hidden files or links.
func pack(dir string, out io.Writer) error {
	tw := tar.NewWriter(out)
	index := false
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(dir, path)
		if err != nil {
			return err
		}
		if rel == "." && d.IsDir() {
			return nil
		}
		if strings.HasPrefix(d.Name(), ".") {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			return nil
		}
		fi, err := d.Info()
		if err != nil {
			return err
		}
		if !fi.Mode().IsRegular() || strings.HasSuffix(strings.ToLower(rel), ".key") || strings.HasSuffix(strings.ToLower(rel), ".pem") {
			return errors.New("static directory contains a link, private key or special file")
		}
		if rel == "index.html" {
			index = true
		}
		if err = tw.WriteHeader(&tar.Header{Name: filepath.ToSlash(rel), Mode: 0644, Size: fi.Size()}); err != nil {
			return err
		}
		f, err := os.Open(path)
		if err != nil {
			return err
		}
		defer f.Close()
		_, err = io.Copy(tw, f)
		return err
	})
	if err != nil {
		return err
	}
	if !index {
		return errors.New("static directory needs an index.html at its root")
	}
	return tw.Close()
}
func (h *Host) database(s Spec) error {
	db := h.db(s.Name)
	if query("container", "inspect", "-f", "{{.Name}}", db) == "" {
		// Only the password variable is forwarded to the database.
		raw, err := os.ReadFile(s.EnvFile)
		if err != nil {
			return err
		}
		var password string
		for _, line := range strings.Split(string(raw), "\n") {
			if strings.HasPrefix(line, "POSTGRES_PASSWORD=") {
				password = strings.TrimSpace(strings.TrimPrefix(line, "POSTGRES_PASSWORD="))
			}
		}
		if password == "" {
			return errors.New("missing POSTGRES_PASSWORD in envFile")
		}
		f, err := os.CreateTemp(h.Root, ".db-")
		if err != nil {
			return err
		}
		defer os.Remove(f.Name())
		_, err = fmt.Fprintln(f, "POSTGRES_PASSWORD="+password)
		f.Close()
		if err != nil {
			return err
		}
		if err = docker("run", "-d", "--restart=unless-stopped", "--name", db, "--network", h.net(s.Name), "--network-alias", "db", "--env-file", f.Name(), "-v", db+":/var/lib/postgresql/data", postgres); err != nil {
			return err
		}
	} else if !running(db) {
		if err := docker("start", db); err != nil {
			return err
		}
	}
	for range 60 {
		if docker("exec", db, "pg_isready", "-h", "127.0.0.1", "-U", "postgres") == nil {
			return nil
		}
		time.Sleep(time.Second)
	}
	return errors.New("database readiness timed out")
}
func (h *Host) create(a *Release, archive io.Reader) error {
	app := h.app(*a)
	args := []string{"create", "--name", app, "--network", h.net(a.Name), "--security-opt=no-new-privileges", "--pids-limit=256", "--memory=512m", "--cpus=1", "--log-opt", "max-size=10m", "--log-opt", "max-file=3"}
	if a.Static != "" {
		args = append(args, caddy, "caddy", "file-server", "--root", "/srv", "--listen", ":8080")
		if archive == nil {
			tmp, err := os.CreateTemp(h.Root, ".site-")
			if err != nil {
				return err
			}
			defer os.Remove(tmp.Name())
			defer tmp.Close()
			if err = pack(a.Static, tmp); err != nil {
				return err
			}
			if _, err = tmp.Seek(0, 0); err != nil {
				return err
			}
			archive = tmp
		}
		a.Static = "snapshot"
	} else {
		if a.EnvFile != "" {
			args = append(args, "--env-file", a.EnvFile)
		}
		if a.Data {
			args = append(args, "-v", h.data(a.Name)+":/data")
		}
		if a.Postgres {
			args = append(args, "-e", "PGHOST=db", "-e", "PGUSER=postgres", "-e", "PGDATABASE=postgres")
		}
		img := a.Image
		if a.ImageID != "" {
			img = a.ImageID
		}
		args = append(args, img)
	}
	if err := docker(args...); err != nil {
		return err
	}
	if archive != nil {
		if err := dockerIO(archive, nil, 5*time.Minute, "cp", "-", app+":/srv/"); err != nil {
			return err
		}
	}
	a.ImageID = query("container", "inspect", "-f", "{{.Image}}", app)
	if a.ImageID == "" {
		return errors.New("unable to resolve application image")
	}
	return docker("start", app)
}

// Probe the candidate on its private network. Redirects do not count.
func (h *Host) probe(a Release) bool {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "docker", "exec", "-i", h.gateway(), "nc", h.app(a), fmt.Sprint(a.Port))
	cmd.Stdin = strings.NewReader("GET " + a.Health + " HTTP/1.1\r\nHost: " + a.Domain + "\r\nConnection: close\r\n\r\n")
	out, err := cmd.StdoutPipe()
	if err != nil || cmd.Start() != nil {
		return false
	}
	resp, err := http.ReadResponse(bufio.NewReader(io.LimitReader(out, 16384)), nil)
	cancel()
	cmd.Wait()
	return err == nil && resp.StatusCode >= 200 && resp.StatusCode < 300
}
func (h *Host) routed(a Release) bool {
	client := http.Client{Timeout: 2 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	req, err := http.NewRequest("GET", fmt.Sprintf("http://127.0.0.1:%d%s", h.LocalPort, a.Health), nil)
	if err != nil {
		return false
	}
	req.Host = a.Domain
	res, err := client.Do(req)
	if err != nil {
		return false
	}
	res.Body.Close()
	return res.StatusCode >= 200 && res.StatusCode < 300
}

var errRecover = errors.New("gateway recovery required, run init and inspect containers")

func (h *Host) activate(a Release, old Site) error {
	h.step(a.Name, "Checking health")
	ok := false
	for range 30 {
		if h.probe(a) {
			ok = true
			break
		}
		time.Sleep(500 * time.Millisecond)
	}
	if !ok {
		return revisionError{errors.New("candidate did not return HTTP 2xx, check its port and health path")}
	}
	app := h.app(a)
	if err := docker("update", "--restart=unless-stopped", app); err != nil {
		return err
	}
	h.step(a.Name, "Verifying traffic")
	before := h.config()
	next := Site{Active: a}
	if old.Active.ID != "" {
		next.Previous = &old.Active
	}
	h.Sites[a.Name] = next
	err := writeFile(h.file(), h.config())
	if err == nil {
		err = h.reload()
		if err == nil && !h.Public {
			err = errors.New("gateway did not serve the new release")
			for range 10 {
				if h.routed(a) {
					err = nil
					break
				}
				time.Sleep(400 * time.Millisecond)
			}
		}
	}
	// Keep the previous container warm until the candidate stays up after
	// the switch. This also covers public mode before DNS or TLS is ready.
	if err == nil {
		checks := 3
		if a.Image != "" {
			checks = 10
		}
		for range checks {
			time.Sleep(time.Second)
			if !h.probe(a) || (!h.Public && !h.routed(a)) {
				err = revisionError{errors.New("new release failed after switching traffic, check application startup and health path")}
				break
			}
		}
	}
	if err != nil {
		if old.Active.ID == "" {
			delete(h.Sites, a.Name)
		} else {
			h.Sites[a.Name] = old
		}
		if restoreErr := writeFile(h.file(), before); restoreErr != nil || h.reload() != nil {
			return errors.Join(errRecover, err)
		}
		return err
	}
	if next.Previous != nil {
		if err = docker("stop", "-t", "10", h.app(*next.Previous)); err != nil {
			fmt.Fprintln(os.Stderr, "warning: previous container still needs attention")
		}
	}
	if old.Previous != nil && old.Previous.ID != a.ID {
		docker("rm", "-fv", h.app(*old.Previous))
		h.removeUnusedEnv(old.Previous.Spec)
	}
	return nil
}
func (h *Host) install(s Spec, restore, commit string) error {
	if err := h.validate(&s); err != nil {
		return err
	}
	old, exists := h.Sites[s.Name]
	if exists {
		if restore != "" {
			return errors.New("restore requires an unused site name")
		}
		h.step(s.Name, "Backing up current release")
		if _, err := h.backup(s.Name); err != nil {
			return fmt.Errorf("pre-deploy backup: %w", err)
		}
	}
	h.step(s.Name, "Starting candidate")
	if err := h.connect(s.Name); err != nil {
		return err
	}
	if s.Postgres {
		if err := h.database(s); err != nil {
			return err
		}
	}
	a := Release{Spec: s, Commit: commit, Created: time.Now().UTC(), ID: randomID(6)}
	var archive io.Reader
	if restore != "" {
		if s.Static != "" {
			f, err := os.Open(filepath.Join(restore, "site.tar"))
			if err != nil {
				return err
			}
			defer f.Close()
			archive = f
		} else if err := h.restoreData(&a, restore); err != nil {
			return err
		}
	}
	err := h.create(&a, archive)
	if err == nil {
		err = h.activate(a, old)
	}
	if err != nil && !errors.Is(err, errRecover) {
		docker("rm", "-fv", h.app(a))
	}
	return err
}
func (h *Host) revert(name string) error {
	old := h.Sites[name]
	if old.Previous == nil {
		return errors.New("no previous release")
	}
	if _, err := h.backup(name); err != nil {
		return err
	}
	app := h.app(*old.Previous)
	if err := docker("start", app); err != nil {
		return err
	}
	target := *old.Previous
	if target.GitHub != nil {
		source := *target.GitHub
		source.Auto = false
		target.GitHub = &source
	}
	if err := h.activate(target, old); err != nil {
		if !errors.Is(err, errRecover) {
			docker("stop", app)
		}
		return err
	}
	return nil
}
func (h *Host) backup(name string) (string, error) {
	site, ok := h.Sites[name]
	if !ok {
		return "", errors.New("unknown site")
	}
	a := site.Active
	base := filepath.Join(h.Root, "backups", name)
	if err := os.MkdirAll(base, 0700); err != nil {
		return "", err
	}
	tmp, err := os.MkdirTemp(base, ".partial-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(tmp)
	save := func(file string, args ...string) error {
		f, err := os.Create(filepath.Join(tmp, file))
		if err != nil {
			return err
		}
		err = dockerIO(nil, f, 30*time.Minute, args...)
		return errors.Join(err, f.Close())
	}
	if a.Static != "" {
		err = save("site.tar", "cp", h.app(a)+":/srv/.", "-")
	} else {
		err = save("image.tar", "image", "save", a.ImageID)
	}
	if err != nil {
		return "", err
	}
	if a.Postgres {
		if err = save("db.dump", "exec", h.db(name), "pg_dump", "-Fc", "-U", "postgres", "postgres"); err != nil {
			return "", err
		}
	}
	if a.Data {
		if err = save("uploads.tar", "run", "--rm", "--network", "none", "-v", h.data(name)+":/files:ro", caddy, "tar", "cf", "-", "-C", "/files", "."); err != nil {
			return "", err
		}
	}
	meta, _ := json.MarshalIndent(a, "", "  ")
	if err = writeFile(filepath.Join(tmp, "release.json"), meta); err != nil {
		return "", err
	}
	path := filepath.Join(base, time.Now().UTC().Format("20060102T150405.000000000Z"))
	return path, os.Rename(tmp, path)
}
func (h *Host) restoreData(a *Release, dir string) error {
	load := func(file string, args ...string) error {
		f, err := os.Open(filepath.Join(dir, file))
		if err != nil {
			return err
		}
		defer f.Close()
		return dockerIO(f, nil, 30*time.Minute, args...)
	}
	var meta Release
	raw, err := os.ReadFile(filepath.Join(dir, "release.json"))
	if err != nil || json.Unmarshal(raw, &meta) != nil || !regexp.MustCompile(`^sha256:[0-9a-f]{64}$`).MatchString(meta.ImageID) {
		return errors.New("missing backup image ID")
	}
	a.ImageID = meta.ImageID
	if err = load("image.tar", "image", "load"); err != nil {
		return err
	}
	if a.Postgres {
		if err = load("db.dump", "exec", "-i", h.db(a.Name), "pg_restore", "--exit-on-error", "-U", "postgres", "-d", "postgres"); err != nil {
			return err
		}
	}
	if a.Data {
		return load("uploads.tar", "run", "--rm", "-i", "--network", "none", "-v", h.data(a.Name)+":/files", caddy, "tar", "xf", "-", "-C", "/files")
	}
	return nil
}
