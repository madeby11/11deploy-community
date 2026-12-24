package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const pollEvery = 5 * time.Minute

// Only deterministic source, build and health failures quarantine a commit.
type revisionError struct{ error }

func (e revisionError) Unwrap() error { return e.error }

type event struct {
	Name, Action, Commit, Release, Error string
	Time                                 time.Time
}

func history(root string) []event {
	var events []event
	b, err := os.ReadFile(filepath.Join(root, "activity.json"))
	if err != nil || json.Unmarshal(b, &events) != nil {
		return []event{}
	}
	return events
}

func (h *Host) record(e event, err error) {
	if !nameRE.MatchString(e.Name) {
		return
	}
	e.Time = time.Now().UTC()
	if err != nil {
		e.Error = err.Error()
		var pe *os.PathError
		if errors.As(err, &pe) {
			e.Error = "host file operation failed, check paths and disk space"
		}
	} else {
		e.Release = h.Sites[e.Name].Active.ID
	}
	events := history(h.Root)
	if len(events) > 0 && e.Error != "" && e.Action == "Check" && events[0].Name == e.Name && events[0].Error == e.Error {
		events = events[1:]
	}
	events = append([]event{e}, events...)
	b, _ := json.Marshal(events[:min(len(events), 100)])
	if writeFile(filepath.Join(h.Root, "activity.json"), b) != nil {
		fmt.Fprintln(os.Stderr, "could not save deployment activity")
	}
}

func (h *Host) step(name, stage string) {
	if h.progress != nil {
		h.progress(name, stage)
	}
}

func (h *Host) deploy(s Spec, restore string) error {
	return h.rollout(s, restore, "")
}

func (h *Host) rollout(s Spec, restore, autoSHA string) (err error) {
	if h.build != nil {
		h.build.reset(s.Name, h.buildRun)
	}
	e := event{Name: s.Name, Action: "Deploy", Commit: autoSHA}
	if autoSHA != "" {
		e.Action = "Auto deploy"
	} else if restore != "" {
		e.Action = "Restore"
	}
	defer func() { h.record(e, err) }()
	if restore != "" {
		s.GitHub = nil
	}
	if s.GitHub != nil {
		if s.Static != "" || s.Image != "" {
			return errors.New("choose GitHub as the only source")
		}
		g := *s.GitHub
		s.GitHub = &g
		if err := g.normalize(); err != nil {
			return err
		}
		// Never accept a caller-supplied numeric ID as a different source.
		g.ID = 0
		old := h.Sites[s.Name].Active.GitHub
		if old != nil && strings.EqualFold(g.Repo, old.Repo) {
			g.ID = old.ID
		}
		if autoSHA != "" && g.ID <= 0 {
			return errors.New("reconnect this GitHub repository before enabling auto deploy")
		}
		check := s
		check.Image = "placeholder"
		if check.Port == 0 {
			check.Port = 8080
		}
		if err = h.validate(&check); err != nil {
			return err
		}
		h.step(s.Name, "Checking branch")
		// Refresh visibility at deploy time without an extra API call on idle polls.
		if g.ID > 0 && g.Branch != "" {
			if err := g.metadata(h.Root); err != nil {
				return err
			}
		}
		if autoSHA == "" {
			e.Commit, err = g.head(h.Root)
			if err != nil {
				return err
			}
		}
		if g.expectedID != 0 && g.ID != g.expectedID {
			return errors.New("repository changed, verify access again")
		}
		dir, err := os.MkdirTemp(h.Root, ".source-")
		if err != nil {
			return err
		}
		defer os.RemoveAll(dir)
		h.step(s.Name, "Downloading commit")
		if err = g.download(h.Root, dir, e.Commit); err != nil {
			return err
		}
		h.step(s.Name, "Preparing build")
		if err = h.buildSource(&s, dir); err != nil {
			return revisionError{err}
		}
	}
	return h.install(s, restore, e.Commit)
}

func (h *Host) rollback(name string) (err error) {
	e := event{Name: name, Action: "Rollback"}
	old := h.Sites[name]
	if old.Previous != nil {
		e.Commit = old.Previous.Commit
	}
	defer func() { h.record(e, err) }()
	return h.revert(name)
}

func (h *Host) setAuto(name, base string, enabled bool) error {
	site := h.Sites[name]
	if site.Active.GitHub == nil || site.Active.ID != base {
		return errors.New("site changed, refresh before changing auto deploy")
	}
	source := *site.Active.GitHub
	source.Auto = enabled
	site.Active.GitHub = &source
	site.Blocked = ""
	h.Sites[name] = site
	return writeFile(h.file(), h.config())
}

// Read a consistent snapshot without taking the operation lock during remote
// lookups. Check the live release again under the lock before applying it.
func (p *panel) poll() { p.pollBranches(nil) }

type watchedBranch struct {
	repo   int64
	branch string
}

func (p *panel) pollBranches(only map[watchedBranch]bool) {
	snapshot, err := readHost(p.root)
	if err != nil {
		return
	}
	for _, name := range snapshot.names() {
		a := snapshot.Sites[name].Active
		if a.GitHub == nil || !a.GitHub.Auto {
			continue
		}
		source := *a.GitHub
		if only != nil && !only[watchedBranch{source.ID, source.Branch}] {
			continue
		}
		sha, lookupErr := source.head(p.root)
		if lookupErr == nil && (sha == a.Commit || sha == snapshot.Sites[name].Blocked) {
			continue
		}
		h, err := openHost(p.root, false, false)
		if err != nil {
			continue
		}
		h.progress = p.progress
		h.build = &p.build
		h.applyUpdate(name, a.ID, sha, lookupErr)
		p.progress("", "")
		h.close()
	}
}
func (h *Host) applyUpdate(name, base, sha string, lookupErr error) {
	site := h.Sites[name]
	a := site.Active
	if a.ID != base || a.GitHub == nil || !a.GitHub.Auto {
		return
	}
	if lookupErr != nil {
		h.record(event{Name: name, Action: "Check"}, lookupErr)
		return
	}
	if sha == a.Commit || sha == site.Blocked || !shaRE.MatchString(sha) {
		return
	}
	s := a.Spec
	s.Static, s.Image = "", ""
	err := h.rollout(s, "", sha)
	var invalid revisionError
	var pathErr *os.PathError
	if errors.As(err, &invalid) && !errors.As(err, &pathErr) && !errors.Is(err, errRecover) {
		// Persist failures across restarts. A new commit or a manual retry can
		// proceed without repeatedly building the same broken revision.
		site.Blocked = sha
		h.Sites[name] = site
		if writeFile(h.file(), h.config()) != nil {
			fmt.Fprintln(os.Stderr, "could not save failed revision")
		}
	}
}
