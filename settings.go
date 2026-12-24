package main

import (
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"
)

func (h *Host) domainSuffix() string {
	if !h.Public {
		return "localhost"
	}
	b, _ := os.ReadFile(filepath.Join(h.Root, "default-domain"))
	return strings.TrimSpace(string(b))
}
func (h *Host) setDomain(base, value string) error {
	if !h.Public || base != h.domainSuffix() {
		return errors.New("refresh before changing the public domain")
	}
	d := strings.TrimPrefix(strings.ToLower(strings.TrimSpace(value)), "*.")
	if d != "" {
		if err := h.validateDomain("", strings.Repeat("a", 31)+"."+d); err != nil || !strings.Contains(d, ".") {
			return errors.New("enter the DNS suffix, for example apps.example.com")
		}
	}
	if err := writeFile(filepath.Join(h.Root, "default-domain"), []byte(d)); err != nil {
		return errors.New("could not save the default domain")
	}
	return nil
}

var envName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,127}$`)
var envID = regexp.MustCompile(`^[a-f0-9]{32}\.list$`)

const maxEnvironment = 32 << 10

func (h *Host) envPrefix(name string) string { return filepath.Join(h.Root, "env-"+name+"-") }
func (h *Host) editable(s Spec) bool {
	if s.Postgres || !nameRE.MatchString(s.Name) {
		return false
	}
	if s.EnvFile == "" {
		return true
	}
	id, ok := strings.CutPrefix(s.EnvFile, h.envPrefix(s.Name))
	return ok && envID.MatchString(id)
}

func applyEnv(values map[string]string, patch string) error {
	if len(patch) > maxEnvironment {
		return errors.New("environment exceeds 32 KiB")
	}
	patch = strings.ReplaceAll(patch, "\r\n", "\n")
	if !utf8.ValidString(patch) || strings.ContainsAny(patch, "\x00\r") {
		return errors.New("use up to 32 KiB of single-line UTF-8 variables")
	}
	seen := map[string]bool{}
	for i, line := range strings.Split(patch, "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		key, v, set := strings.Cut(line, "=")
		if !set {
			key = strings.TrimPrefix(key, "-")
		}
		if !envName.MatchString(key) || seen[key] || !set && !strings.HasPrefix(line, "-") {
			return fmt.Errorf("line %d: use KEY=value or -KEY once per variable", i+1)
		}
		seen[key] = true
		if set {
			values[key] = v
		} else {
			delete(values, key)
		}
	}
	if len(values) > 128 {
		return errors.New("use at most 128 variables")
	}
	return nil
}
func (h *Host) environment(s Spec) (map[string]string, error) {
	values := map[string]string{}
	if !h.editable(s) {
		return nil, errors.New("the environment is managed on the host")
	}
	if s.EnvFile != "" {
		fi, err := os.Lstat(s.EnvFile)
		if err != nil || !fi.Mode().IsRegular() || fi.Mode().Perm()&0077 != 0 || fi.Size() > maxEnvironment {
			return nil, errors.New("check the private environment file on the host")
		}
		data, err := os.ReadFile(s.EnvFile)
		if err != nil || applyEnv(values, string(data)) != nil {
			return nil, errors.New("could not load environment")
		}
	}
	return values, nil
}

func (h *Host) deployWithEnv(s Spec, patch string) error {
	if strings.TrimSpace(patch) == "" {
		return h.deploy(s, "")
	}
	values, err := h.environment(s)
	if err != nil {
		return err
	}
	if err := applyEnv(values, patch); err != nil {
		return err
	}
	var b strings.Builder
	for _, k := range slices.Sorted(maps.Keys(values)) {
		fmt.Fprintf(&b, "%s=%s\n", k, values[k])
	}
	if b.Len() > maxEnvironment {
		return errors.New("environment exceeds 32 KiB")
	}
	s.EnvFile = ""
	if b.Len() > 0 {
		s.EnvFile = h.envPrefix(s.Name) + randomID(16) + ".list"
		if writeFile(s.EnvFile, []byte(b.String())) != nil {
			return errors.New("could not save environment")
		}
	}
	s.editEnv = true
	err = h.deploy(s, "")
	if err != nil && !errors.Is(err, errRecover) && s.EnvFile != "" {
		os.Remove(s.EnvFile)
	}
	return err
}

func (h *Host) removeUnusedEnv(s Spec) {
	if s.EnvFile == "" || !h.editable(s) {
		return
	}
	for _, v := range h.Sites {
		if v.Active.EnvFile == s.EnvFile || v.Previous != nil && v.Previous.EnvFile == s.EnvFile {
			return
		}
	}
	os.Remove(s.EnvFile)
}
