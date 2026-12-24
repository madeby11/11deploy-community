package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
)

const panelToken = "github-panel.token"

// A file provisioned by the operator takes precedence. Never replace or
// remove it from a browser session, even if it is currently unreadable.
func githubAccess(root string) string {
	for _, entry := range []struct{ file, mode string }{{"github.token", "host"}, {panelToken, "panel"}} {
		if _, err := os.Lstat(filepath.Join(root, entry.file)); !errors.Is(err, os.ErrNotExist) {
			return entry.mode
		}
	}
	return "none"
}

type panelCredential struct {
	App     *githubApp `json:",omitempty"`
	Version string
	Token   string
}

func readCredential(path string) ([]byte, error) {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 || info.Size() > 8192 {
		return nil, errors.New("GitHub access requires a private token file (0600)")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, errors.New("could not read GitHub credentials")
	}
	return raw, nil
}
func savedConnection(root string) (panelCredential, error) {
	var c panelCredential
	b, err := readCredential(filepath.Join(root, panelToken))
	if err != nil {
		return c, err
	}
	if json.Unmarshal(b, &c) != nil || c.Version == "" {
		return panelCredential{}, errors.New("invalid saved GitHub connection")
	}
	return c, nil
}
func githubToken(root string) (string, error) {
	var value string
	switch githubAccess(root) {
	case "host":
		raw, err := readCredential(filepath.Join(root, "github.token"))
		if err != nil {
			return "", err
		}
		value = strings.TrimSpace(string(raw))
	case "panel":
		saved, err := savedConnection(root)
		if err != nil {
			return "", err
		}
		if saved.App != nil {
			return saved.appToken()
		}
		value = saved.Token
	default:
		return "", nil
	}
	if value == "" || len(value) > 4096 || strings.ContainsAny(value, " \t\r\n") {
		return "", errors.New("cannot read the GitHub token file")
	}
	return value, nil
}

type privateRepository struct {
	Name    string `json:"full_name"`
	Branch  string `json:"default_branch"`
	Private bool   `json:"private"`
	ID      int64  `json:"id"`
}

func listRepos(token string, page int, app bool) (map[string]any, error) {
	if token == "" {
		return nil, errors.New("connect GitHub to browse private repositories")
	}
	if page < 1 || page > 1000 {
		return nil, errors.New("invalid page number")
	}
	endpoint := fmt.Sprintf("user/repos?visibility=private&sort=pushed&per_page=30&page=%d", page)
	if app {
		endpoint = fmt.Sprintf("installation/repositories?per_page=30&page=%d", page)
	}
	r, err := githubGET(token, endpoint)
	if err != nil {
		return nil, err
	}
	defer r.Close()
	var list []privateRepository
	if app {
		var data struct{ Repositories []privateRepository }
		if err = decodeGitHub(r, &data); err != nil {
			return nil, err
		}
		list = data.Repositories
	} else if err = decodeGitHub(r, &list); err != nil {
		return nil, err
	}
	repos := []privateRepository{}
	for _, repo := range list {
		if (app || repo.Private) && repo.ID > 0 && repoRE.MatchString(repo.Name) {
			repos = append(repos, repo)
		}
	}
	return map[string]any{"repos": repos, "more": len(list) == 30}, nil
}

// This handler is reachable only after the usual host, origin and
// authenticated session checks. Accept secrets only in a bounded JSON body.
func (p *panel) githubAction(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Token       string
		Version     string
		Repo        string
		Branch      string
		Page        int
		Code, State string
	}
	if r.Header.Get("Content-Type") != "application/json" || json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192)).Decode(&in) != nil {
		http.Error(w, "invalid GitHub request", 400)
		return
	}
	var out any
	var err error
	switch r.URL.Path {
	case "/api/github/app/start", "/api/github/app/finish":
		out, err = p.registerApp(r, in.Code, in.State)
		if errors.Is(err, errAppBusy) {
			http.Error(w, err.Error(), 409)
			return
		}
	case "/api/github/repos":
		var token string
		token, err = githubToken(p.root)
		if err == nil {
			c, _ := savedConnection(p.root)
			out, err = listRepos(token, in.Page, githubAccess(p.root) == "panel" && c.App != nil)
		}
	case "/api/github/check":
		source := GitHubSource{Repo: in.Repo, Branch: in.Branch}
		var sha string
		sha, err = source.head(p.root)
		out = map[string]any{"repo": source.Repo, "id": source.ID, "private": source.Private, "branch": source.Branch, "commit": sha}
	case "/api/github/connect", "/api/github/disconnect":
		h, lockErr := openHost(p.root, false, false)
		if lockErr != nil {
			http.Error(w, lockErr.Error(), 409)
			return
		}
		defer h.close()
		mode := githubAccess(p.root)
		if mode == "host" {
			http.Error(w, "GitHub access is managed on the host", 409)
			return
		}
		path := filepath.Join(p.root, panelToken)
		if r.URL.Path == "/api/github/disconnect" {
			saved, readErr := savedConnection(p.root)
			if mode != "panel" || readErr != nil || saved.Version != in.Version {
				http.Error(w, "GitHub connection changed, reload before disconnecting", 409)
				return
			}
			if os.Remove(path) != nil {
				http.Error(w, "could not remove the panel connection", 409)
				return
			}
			out = true
		} else {
			if mode == "panel" {
				http.Error(w, "disconnect the previous account before connecting a new one", 409)
				return
			}
			token := strings.TrimSpace(in.Token)
			if len(token) < 16 || len(token) > 4096 || strings.ContainsAny(token, " \t\r\n") {
				http.Error(w, "enter a GitHub read token", 400)
				return
			}
			// Authenticate and verify listing before making the credential durable.
			var page map[string]any
			page, err = listRepos(token, 1, false)
			if err == nil {
				saved := panelCredential{Version: randomID(16), Token: token}
				b, _ := json.Marshal(saved)
				if writeFile(path, b) != nil {
					err = errors.New("could not save GitHub access on the host")
				}
				page["version"] = saved.Version
				out = page
			}
		}
	default:
		http.NotFound(w, r)
		return
	}
	if err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	respond(w, out)
}
