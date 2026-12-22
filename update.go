package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/ed25519"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"
)

var version = "dev"

const updateDir = "/etc/11deploy"
const program = "/usr/local/bin/11deploy"

var releasePattern = regexp.MustCompile(`^(0|[1-9][0-9]{0,5})\.(0|[1-9][0-9]{0,5})\.(0|[1-9][0-9]{0,5})$`)

type releaseInfo struct{ version, digest string }

func verifiedManifest(raw, sig, key []byte, channel, arch string, now time.Time) (releaseInfo, error) {
	block, _ := pem.Decode(key)
	invalid := errors.New("invalid release signing key")
	if block == nil {
		return releaseInfo{}, invalid
	}
	parsed, err := x509.ParsePKIXPublicKey(block.Bytes)
	pub, ok := parsed.(ed25519.PublicKey)
	if err != nil || !ok {
		return releaseInfo{}, invalid
	}
	if !ed25519.Verify(pub, raw, sig) {
		return releaseInfo{}, errors.New("release signature check failed")
	}
	f := strings.Fields(string(raw))
	if len(f) != 6 || f[0] != "11deploy-v1" || f[1] != channel || f[2] != arch || !releasePattern.MatchString(f[3]) {
		return releaseInfo{}, errors.New("wrong release channel, version or architecture")
	}
	expiry, err := strconv.ParseInt(f[4], 10, 64)
	if err != nil || expiry <= now.Unix() {
		return releaseInfo{}, errors.New("expired release manifest")
	}
	if b, err := hex.DecodeString(f[5]); err != nil || len(b) != sha256.Size {
		return releaseInfo{}, errors.New("invalid release checksum")
	}
	return releaseInfo{f[3], f[5]}, nil
}

func newer(next, current string) bool {
	if !releasePattern.MatchString(next) || !releasePattern.MatchString(current) {
		return false
	}
	left, right := strings.Split(next, "."), strings.Split(current, ".")
	for i := range left {
		a, _ := strconv.Atoi(left[i])
		b, _ := strconv.Atoi(right[i])
		if a != b {
			return a > b
		}
	}
	return false
}

func fetchRelease(address string, limit int64) ([]byte, error) {
	client := http.Client{Timeout: 2 * time.Minute, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := client.Get(address)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("release server returned HTTP %d", res.StatusCode)
	}
	b, err := io.ReadAll(io.LimitReader(res.Body, limit+1))
	if err != nil || int64(len(b)) > limit {
		return nil, errors.New("unreadable or oversized release file")
	}
	return b, nil
}

// Never extract paths supplied by the archive. Only replace the CLI and its embedded panel.
func extractProgram(raw []byte, digest, arch string) ([]byte, error) {
	if fmt.Sprintf("%x", sha256.Sum256(raw)) != digest {
		return nil, errors.New("release checksum mismatch")
	}
	gz, err := gzip.NewReader(bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	defer gz.Close()
	tr := tar.NewReader(io.LimitReader(gz, 128<<20))
	for {
		hdr, err := tr.Next()
		if err != nil {
			return nil, errors.New("no matching binary in release")
		}
		if hdr.Name == "dist/11deploy-linux-"+arch && hdr.Typeflag == tar.TypeReg && hdr.Size > 0 && hdr.Size <= 64<<20 {
			return io.ReadAll(tr)
		}
	}
}

func checkAttempt(path, digest string, retry bool) error {
	last, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	if !retry && strings.TrimSpace(string(last)) == digest {
		return errors.New("release already attempted, inspect the update log before running 11deploy update --retry")
	}
	return nil
}

func update(root string, check, retry bool) error {
	if runtime.GOOS != "linux" || root != "/var/lib/11deploy" || !releasePattern.MatchString(version) {
		return errors.New("updates require an installed, versioned Linux release")
	}
	raw, err := os.ReadFile(updateDir + "/origin")
	if err != nil {
		return err
	}
	origin := strings.TrimSuffix(strings.TrimSpace(string(raw)), "/")
	u, err := url.Parse(origin)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.Fragment != "" || u.RawQuery != "" {
		return errors.New("configure a trusted HTTPS release origin")
	}
	channel := "stable"
	if raw, err = os.ReadFile(updateDir + "/channel"); err == nil {
		channel = strings.TrimSpace(string(raw))
	} else if !os.IsNotExist(err) {
		return err
	}
	if channel != "stable" && channel != "beta" {
		return errors.New("unknown channel")
	}
	key, err := os.ReadFile(updateDir + "/release.pub")
	if err != nil {
		return err
	}
	base := origin + "/" + channel + "/"
	manifest := base + runtime.GOARCH + ".manifest"
	manifestBytes, err := fetchRelease(manifest, 4096)
	if err != nil {
		return err
	}
	sig, err := fetchRelease(manifest+".sig", ed25519.SignatureSize)
	if err != nil {
		return err
	}
	rel, err := verifiedManifest(manifestBytes, sig, key, channel, runtime.GOARCH, time.Now())
	if err != nil {
		return err
	}
	fmt.Printf("Installed %s, %s channel %s\n", version, channel, rel.version)
	if check || !newer(rel.version, version) {
		return nil
	}
	raw, err = fetchRelease(base+rel.version+"/11deploy-linux-"+runtime.GOARCH+".tar.gz", 64<<20)
	if err != nil {
		return err
	}
	bin, err := extractProgram(raw, rel.digest, runtime.GOARCH)
	if err != nil {
		return err
	}
	// A persistent timer can run alongside a delayed nightly backup at boot.
	h, err := lockHost(root, false, false, true)
	if err != nil {
		return err
	}
	defer h.close()
	if _, err = verifiedManifest(manifestBytes, sig, key, channel, runtime.GOARCH, time.Now()); err != nil {
		return err
	}
	self, err := os.Stat("/proc/self/exe")
	if err != nil {
		return err
	}
	live, err := os.Stat(program)
	if err != nil || !os.SameFile(self, live) {
		return errors.New("installed binary changed, run the installed updater again")
	}
	attempt := updateDir + "/last-attempt"
	if err := checkAttempt(attempt, rel.digest, retry); err != nil {
		return err
	}
	for _, name := range h.names() {
		if _, err = h.backup(name); err != nil {
			return fmt.Errorf("pre-update backup of %s: %w", name, err)
		}
	}
	// Record before restarting, so a rollback or interruption cannot cause
	// the same release to restart the panel and duplicate backups every day.
	if err := writeFile(attempt, []byte(rel.digest+"\n")); err != nil {
		return err
	}
	return activate(program, bin, rel.version, restartPanel)
}

func activate(path string, bin []byte, next string, restart func(string) error) error {
	candidate, previous := path+".next", path+".previous"
	if err := writeFile(candidate, bin); err != nil {
		return err
	}
	defer os.Remove(candidate)
	if err := os.Chmod(candidate, 0755); err != nil {
		return err
	}
	if err := os.Remove(previous); err != nil && !os.IsNotExist(err) {
		return err
	}
	if err := os.Link(path, previous); err != nil {
		return err
	}
	if err := os.Rename(candidate, path); err != nil {
		return err
	}
	if err := restart(next); err != nil {
		if restore := os.Rename(previous, path); restore != nil {
			return fmt.Errorf("panel failed, could not restore previous binary: %w", restore)
		}
		if restore := restart(version); restore != nil {
			return fmt.Errorf("restored binary, panel still unhealthy: %w", restore)
		}
		return fmt.Errorf("update failed, previous panel restored: %w", err)
	}
	return nil
}

func restartPanel(expected string) error {
	if err := exec.Command("systemctl", "restart", "11deploy.service").Run(); err != nil {
		return err
	}
	client := http.Client{Timeout: 3 * time.Second, Transport: &http.Transport{DisableKeepAlives: true}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	for i := 0; i < 15; i++ {
		time.Sleep(time.Second)
		res, err := client.Get("http://" + panelAddr + "/healthz")
		if err != nil {
			continue
		}
		b, err := io.ReadAll(io.LimitReader(res.Body, 128))
		res.Body.Close()
		if err == nil && res.StatusCode == 200 && strings.TrimSpace(string(b)) == expected {
			return nil
		}
	}
	return errors.New("panel health or version check failed")
}

// updatePreference only affects future timer runs. Manual updates remain available.
func updatePreference(dir, enabled string) (bool, error) {
	marker := dir + "/paused"
	switch enabled {
	case "true":
		if err := os.Remove(marker); err != nil && !os.IsNotExist(err) {
			return false, err
		}
	case "false":
		if err := writeFile(marker, []byte("paused\n")); err != nil {
			return false, err
		}
	case "":
	default:
		return false, errors.New("expected true or false")
	}
	_, err := os.Stat(marker)
	if os.IsNotExist(err) {
		return true, nil
	}
	return false, err
}

func (p *panel) updateSettings(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 256)
	if err := r.ParseForm(); err != nil {
		http.Error(w, "invalid settings", 400)
		return
	}
	enabled := r.PostForm.Get("enabled")
	_, originErr := os.Stat(updateDir + "/origin")
	_, keyErr := os.Stat(updateDir + "/release.pub")
	if p.root != "/var/lib/11deploy" || runtime.GOOS != "linux" || originErr != nil || keyErr != nil || !releasePattern.MatchString(version) {
		if enabled != "" {
			http.Error(w, "signed updates are not configured", 409)
			return
		}
		respond(w, map[string]any{"version": version, "configured": false})
		return
	}
	if enabled != "" && enabled != "true" && enabled != "false" {
		http.Error(w, "invalid update preference", 400)
		return
	}
	on, err := updatePreference(updateDir, enabled)
	if err != nil {
		http.Error(w, "could not read or change automatic updates", 500)
		return
	}
	respond(w, map[string]any{"version": version, "configured": true, "enabled": on})
}
