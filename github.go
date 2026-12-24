package main

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// GitHubSource contains no credentials. Freeze the detected branch and build
// method on first success so a later commit cannot change the deployment type.
type GitHubSource struct {
	ID         int64 `json:"id,omitempty"`
	Private    bool  `json:"private,omitempty"`
	expectedID int64
	Repo       string `json:"repo"`
	Branch     string `json:"branch,omitempty"`
	Directory  string `json:"directory,omitempty"`
	Build      string `json:"build,omitempty"`
	Output     string `json:"output,omitempty"`
	Auto       bool   `json:"auto,omitempty"`
}

var (
	repoRE = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9-]{0,38}/[a-zA-Z0-9_.-]{1,100}$`)
	refRE  = regexp.MustCompile(`^[a-zA-Z0-9_][a-zA-Z0-9_./-]{0,199}$`)
	shaRE  = regexp.MustCompile(`^[a-f0-9]{40}$`)
)

func safeRelative(s string) bool {
	if !refRE.MatchString(s) || strings.Contains(s, "..") || strings.HasSuffix(s, ".") || strings.HasSuffix(s, ".lock") {
		return false
	}
	for _, part := range strings.Split(s, "/") {
		if part == "" || strings.HasPrefix(part, ".") {
			return false
		}
	}
	return true
}

func (g *GitHubSource) normalize() error {
	repo := strings.TrimSuffix(strings.TrimSpace(g.Repo), "/")
	repo = strings.TrimPrefix(strings.TrimPrefix(repo, "https://github.com/"), "git@github.com:")
	g.Repo = strings.TrimSuffix(repo, ".git")
	if !repoRE.MatchString(g.Repo) || strings.HasSuffix(g.Repo, ".git") || strings.HasSuffix(g.Repo, "/.") || strings.HasSuffix(g.Repo, "/..") {
		return errors.New("use a GitHub repository URL or owner/repository")
	}
	if g.Directory == "." {
		g.Directory = ""
	}
	for _, p := range []string{g.Directory, g.Branch, g.Output} {
		if p != "" && !safeRelative(p) {
			return errors.New("use a simple branch and relative folder names without hidden or parent directories")
		}
	}
	switch g.Build {
	case "", "static", "dockerfile", "npm":
	default:
		return errors.New("choose static, npm or Dockerfile")
	}
	return nil
}

func githubRequest(root, endpoint string) (io.ReadCloser, error) {
	token, err := githubToken(root)
	if err != nil {
		return nil, err
	}
	return githubGET(token, endpoint)
}

// Follow only GitHub's archive redirect, never forwarding Authorization.
func githubGET(token, endpoint string) (io.ReadCloser, error) {
	req, err := http.NewRequest("GET", "https://api.github.com/"+endpoint, nil)
	if err != nil {
		return nil, errors.New("invalid GitHub request")
	}
	req.Header.Set("User-Agent", "11Deploy")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	c := http.Client{Timeout: 90 * time.Second, CheckRedirect: func(next *http.Request, via []*http.Request) error {
		if len(via) != 1 || next.URL.Scheme != "https" || next.URL.Host != "codeload.github.com" || next.URL.User != nil {
			return http.ErrUseLastResponse
		}
		next.Header.Del("Authorization")
		return nil
	}}
	res, err := c.Do(req)
	if err != nil {
		return nil, errors.New("cannot reach GitHub, check the host connection")
	}
	if res.StatusCode != 200 {
		res.Body.Close()
		switch res.StatusCode {
		case 404:
			return nil, errors.New("repository or branch not found, check spelling and private repository access")
		case 403, 429:
			return nil, errors.New("GitHub denied access or rate limited requests, check token permissions or retry later")
		case 401:
			return nil, errors.New("GitHub rejected the host token")
		}
		return nil, fmt.Errorf("GitHub returned HTTP %d", res.StatusCode)
	}
	return res.Body, nil
}

func githubJSON(root, endpoint string, v any) error {
	r, err := githubRequest(root, endpoint)
	if err != nil {
		return err
	}
	defer r.Close()
	return decodeGitHub(r, v)
}
func decodeGitHub(r io.Reader, v any) error {
	if err := json.NewDecoder(io.LimitReader(r, 1<<20)).Decode(v); err != nil {
		return errors.New("unexpected GitHub response")
	}
	return nil
}
func (g *GitHubSource) metadata(root string) error {
	endpoint := "repos/" + g.Repo
	if g.ID > 0 {
		endpoint = g.endpoint()
	}
	var meta struct {
		ID      int64
		Private bool
		Branch  string `json:"default_branch"`
	}
	if err := githubJSON(root, endpoint, &meta); err != nil {
		return err
	}
	if meta.ID <= 0 || (g.ID != 0 && g.ID != meta.ID) {
		return errors.New("GitHub repository identity changed")
	}
	g.ID = meta.ID
	g.Private = meta.Private
	if g.Branch == "" {
		if !safeRelative(meta.Branch) {
			return errors.New("specify a supported branch")
		}
		g.Branch = meta.Branch
	}
	return nil
}

func (g *GitHubSource) head(root string) (string, error) {
	if err := g.normalize(); err != nil {
		return "", err
	}
	if g.ID <= 0 || g.Branch == "" {
		if err := g.metadata(root); err != nil {
			return "", err
		}
	}
	var ref struct{ Object struct{ SHA string } }
	if err := githubJSON(root, g.endpoint()+"/git/ref/heads/"+g.Branch, &ref); err != nil {
		return "", err
	}
	if !shaRE.MatchString(ref.Object.SHA) {
		return "", errors.New("no commit found for this branch")
	}
	return ref.Object.SHA, nil
}

// A reused owner/name must never grant access to an existing application.
func (g GitHubSource) endpoint() string { return "repositories/" + strconv.FormatInt(g.ID, 10) }

func (g GitHubSource) download(root, dir, sha string) error {
	r, err := githubRequest(root, g.endpoint()+"/zipball/"+sha)
	if err != nil {
		return err
	}
	defer r.Close()
	const limit = 32 << 20
	b, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil {
		return errors.New("GitHub download interrupted")
	}
	if len(b) > limit {
		return revisionError{errors.New("GitHub ZIP exceeds 32 MiB")}
	}
	z, err := zip.NewReader(bytes.NewReader(b), int64(len(b)))
	if err != nil {
		return errors.New("invalid GitHub archive")
	}
	if err := extractRepo(dir, z, g.Directory); err != nil {
		return revisionError{err}
	}
	return nil
}

func extractRepo(dir string, z *zip.Reader, sub string) error {
	if len(z.File) > 5000 {
		return errors.New("repository exceeds 5000 entries")
	}
	var selected zip.Reader
	for _, file := range z.File {
		_, name, found := strings.Cut(file.Name, "/")
		if !found || name == "" {
			continue
		}
		if sub != "" {
			var ok bool
			name, ok = strings.CutPrefix(name, sub+"/")
			if !ok || name == "" {
				continue
			}
		}
		if !filepath.IsLocal(name) || filepath.ToSlash(filepath.Clean(name)) != strings.TrimSuffix(name, "/") {
			return errors.New("invalid repository path")
		}
		lower := strings.ToLower(filepath.Base(name))
		if lower == ".env" || strings.HasPrefix(lower, ".env.") && lower != ".env.example" || strings.HasSuffix(lower, ".pem") || strings.HasSuffix(lower, ".key") {
			return errors.New("remove environment files and private keys from the project folder")
		}
		copy := *file
		copy.Name = name
		selected.File = append(selected.File, &copy)
	}
	if len(selected.File) == 0 {
		return errors.New("project folder is empty or missing")
	}
	return unpack(dir, &selected)
}

func (g *GitHubSource) detect(dir string) error {
	has := func(path string) bool {
		f, err := os.Stat(filepath.Join(dir, path))
		return err == nil && f.Mode().IsRegular()
	}
	if g.Build == "" {
		switch {
		case has("Dockerfile"):
			g.Build = "dockerfile"
		case has("package.json"):
			g.Build = "npm"
		default:
			g.Build = "static"
		}
	}
	if g.Build != "npm" && g.Output != "" {
		return errors.New("output folder applies only to npm builds")
	}
	switch g.Build {
	case "static":
		if !has("index.html") {
			return errors.New("no index.html, select the folder containing the published site")
		}
		// A repository root is often a source tree. Do not serve arbitrary files.
		return filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() && path != dir && strings.HasPrefix(d.Name(), ".") {
				return filepath.SkipDir
			}
			if d.IsDir() || strings.HasPrefix(d.Name(), ".") {
				return nil
			}
			switch strings.ToLower(filepath.Ext(d.Name())) {
			case ".html", ".htm", ".css", ".js", ".mjs", ".svg", ".webp", ".jpg", ".jpeg", ".png", ".gif", ".avif", ".ico", ".woff", ".woff2", ".ttf", ".otf", ".mp4", ".webm", ".webmanifest", ".wasm":
				return nil
			}
			switch d.Name() {
			case "robots.txt", "sitemap.xml", "manifest.json":
				return nil
			}
			if strings.HasSuffix(strings.ToLower(d.Name()), ".md") || d.Name() == "LICENSE" {
				return os.Remove(path)
			}
			return errors.New("unexpected files in static site, choose a folder containing only public web assets")
		})
	case "npm":
		if !has("package.json") || !has("package-lock.json") {
			return errors.New("npm needs package.json and package-lock.json, or add a Dockerfile")
		}
		if g.Output == "" {
			g.Output = "dist"
		}
	case "dockerfile":
		if !has("Dockerfile") {
			return errors.New("no Dockerfile in the project folder")
		}
	}
	return nil
}

func (h *Host) buildSource(s *Spec, dir string) error {
	g := s.GitHub
	if err := g.detect(dir); err != nil {
		return err
	}
	if g.Build != "dockerfile" && s.EnvFile != "" {
		return errors.New("runtime variables require a Dockerfile or image")
	}
	if g.Build == "static" {
		s.Static = dir
		return nil
	}
	idFile := filepath.Join(h.Root, ".image-"+randomID(12))
	defer os.Remove(idFile)
	args := []string{"build", "--iidfile", idFile}
	var input io.Reader
	if g.Build == "npm" {
		// The output is a validated relative path, never a shell expression.
		recipe := `FROM node:22-alpine AS build
WORKDIR /project
COPY . .
RUN npm ci && npm run build
FROM ` + caddy + `
COPY --from=build /project/` + g.Output + `/ /srv/
CMD ["caddy","file-server","--root","/srv","--listen",":8080"]
`
		input = strings.NewReader(recipe)
		args = append(args, "-f", "-")
		s.Port = 8080
	}
	var out io.Writer = io.Discard
	if h.build != nil {
		out = h.build
		defer h.build.flush()
	}
	if dockerIO(input, out, 15*time.Minute, append(args, dir)...) != nil {
		return errors.New("image build failed, check Docker BuildKit and the project build locally")
	}
	raw, _ := os.ReadFile(idFile)
	s.Image = strings.TrimSpace(string(raw))
	if !regexp.MustCompile(`^sha256:[a-f0-9]{64}$`).MatchString(s.Image) {
		return errors.New("could not identify the built image")
	}
	if s.Port == 0 {
		ports := strings.Fields(query("image", "inspect", "-f", "{{range $p, $_ := .Config.ExposedPorts}}{{$p}} {{end}}", s.Image))
		if len(ports) == 1 && strings.HasSuffix(ports[0], "/tcp") {
			s.Port, _ = strconv.Atoi(strings.TrimSuffix(ports[0], "/tcp"))
		}
		if s.Port == 0 {
			return errors.New("specify the app HTTP port or expose one TCP port in the Dockerfile")
		}
	}
	return nil
}
