package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"
)

const usage = `11deploy version | update [--check | --retry]
11deploy init [--public] | serve | approve CODE | list
11deploy admin [reset] USER DOMAIN | admin off
11deploy deploy SITE.json | rollback NAME | backup NAME | backup-all
11deploy restore BACKUP_DIR NEW_NAME NEW_DOMAIN [ENV_FILE]`

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
func rootDir() string {
	if dir := os.Getenv("ELEVEN_HOME"); dir != "" {
		return dir
	}
	if runtime.GOOS == "linux" {
		return "/var/lib/11deploy"
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, "11/local/11deploy/state")
}
func readSpec(path string) (Spec, error) {
	var s Spec
	raw, err := os.ReadFile(path)
	if err != nil {
		return s, err
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err = dec.Decode(&s); err != nil || dec.Decode(new(any)) != io.EOF {
		return s, errors.New("invalid site JSON, check field names and types")
	}
	if s.Static != "" && !filepath.IsAbs(s.Static) {
		s.Static = filepath.Join(filepath.Dir(path), s.Static)
	}
	return s, nil
}
func run(args []string) error {
	if len(args) == 0 {
		return errors.New(usage)
	}
	if len(args) == 1 && args[0] == "version" {
		fmt.Println(version)
		return nil
	}
	root := rootDir()
	if !filepath.IsAbs(root) {
		return errors.New("ELEVEN_HOME must be absolute")
	}
	if args[0] == "update" && (len(args) == 1 || len(args) == 2 && (args[1] == "--check" || args[1] == "--retry")) {
		return update(root, len(args) == 2 && args[1] == "--check", len(args) == 2 && args[1] == "--retry")
	}
	if args[0] == "approve" && len(args) == 2 {
		code := strings.ToLower(args[1])
		if !regexp.MustCompile("^[a-f0-9]{8}$").MatchString(code) {
			return errors.New("invalid pairing code")
		}
		path := filepath.Join(root, "pair-"+code)
		return os.Rename(path, path+".ok")
	}
	if args[0] == "serve" && len(args) == 1 {
		return serve(root)
	}
	init := args[0] == "init"
	public := len(args) == 2 && args[1] == "--public"
	if init && len(args) != 1 && !public {
		return errors.New(usage)
	}
	// Let the nightly backup queue behind an in-flight build.
	h, err := lockHost(root, init, public, args[0] == "backup-all")
	if err != nil {
		return err
	}
	defer h.close()
	switch {
	case args[0] == "admin":
		return h.setupAdmin(args[1:])
	case init:
		return h.init()
	case args[0] == "list":
		for _, n := range h.names() {
			a := h.Sites[n].Active
			fmt.Printf("%s\t%s\t%s\thealthy=%t\n", n, a.Domain, a.ID, h.probe(a))
		}
		return nil
	case args[0] == "deploy" && len(args) == 2:
		s, err := readSpec(args[1])
		if err != nil {
			return err
		}
		return h.deploy(s, "")
	case args[0] == "rollback" && len(args) == 2:
		return h.rollback(args[1])
	case args[0] == "backup" && len(args) == 2:
		path, err := h.backup(args[1])
		if err == nil {
			fmt.Println(path)
		}
		return err
	case args[0] == "backup-all":
		var result error
		for _, name := range h.names() {
			if _, err := h.backup(name); err != nil {
				result = errors.Join(result, fmt.Errorf("%s: %w", name, err))
			}
		}
		return result
	case args[0] == "restore" && (len(args) == 4 || len(args) == 5):
		var a Release
		raw, err := os.ReadFile(filepath.Join(args[1], "release.json"))
		if err != nil || json.Unmarshal(raw, &a) != nil {
			return errors.New("invalid backup metadata")
		}
		a.Name = args[2]
		a.Domain = args[3]
		if len(args) == 5 {
			a.EnvFile = args[4]
		}
		if !nameRE.MatchString(a.Name) {
			return errors.New("invalid site name")
		}
		if a.Data || a.Postgres {
			var volumes bytes.Buffer
			if err := dockerIO(nil, &volumes, 10*time.Second, "volume", "ls", "--format", "{{.Name}}"); err != nil {
				return err
			}
			for _, v := range strings.Fields(volumes.String()) {
				if v == h.data(a.Name) || v == h.db(a.Name) {
					return errors.New("restore requires fresh volumes")
				}
			}
		}
		return h.deploy(a.Spec, args[1])
	}
	return errors.New(usage)
}
