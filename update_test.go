package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestSignedChannel(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	pk, err := x509.MarshalPKIXPublicKey(pub)
	if err != nil {
		t.Fatal(err)
	}
	public := pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: pk})
	now := time.Unix(2000000000, 0)
	valid := "11deploy-v1 stable amd64 1.2.3 2000000001 " + strings.Repeat("0", 64) + "\n"
	for _, test := range []struct {
		from, to string
		good     bool
	}{
		{"", "", true}, {"stable", "beta", false}, {"amd64", "arm64", false}, {"1.2.3", "1.2", false},
		{"1.2.3", "01.2.3", false}, {"1.2.3", "../bad", false}, {"2000000001", "2000000000", false}, {"00000000\n", "bogus\n", false},
	} {
		raw := []byte(valid)
		if test.from != "" {
			raw = []byte(strings.Replace(valid, test.from, test.to, 1))
		}
		sig := ed25519.Sign(priv, raw)
		_, err := verifiedManifest(raw, sig, public, "stable", "amd64", now)
		if (err == nil) != test.good {
			t.Fatalf("replace %q: %v", test.from, err)
		}
		sig[0] ^= 1
		if _, err := verifiedManifest(raw, sig, public, "stable", "amd64", now); err == nil {
			t.Fatal("accepted changed signature")
		}
	}
	if !newer("1.10.0", "1.9.9") || newer("1.0.0", "1.0.0") || newer("0.99.99", "1.0.0") || newer("dev", "0.1.0") {
		t.Fatal("version ordering")
	}
}

func TestUpdateArchive(t *testing.T) {
	var out bytes.Buffer
	gz := gzip.NewWriter(&out)
	tw := tar.NewWriter(gz)
	for _, name := range []string{"../../not-a-target", "dist/11deploy-linux-arm64"} {
		if err := tw.WriteHeader(&tar.Header{Name: name, Size: 3, Mode: 0755}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte("bin")); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	digest := fmt.Sprintf("%x", sha256.Sum256(out.Bytes()))
	if b, err := extractProgram(out.Bytes(), digest, "arm64"); err != nil || string(b) != "bin" {
		t.Fatal(err)
	}
	if _, err := extractProgram(out.Bytes(), digest, "amd64"); err == nil {
		t.Fatal("wrong arch")
	}
	if _, err := extractProgram(out.Bytes(), "", "arm64"); err == nil {
		t.Fatal("wrong hash")
	}
}

func TestPanelRollback(t *testing.T) {
	path := filepath.Join(t.TempDir(), "panel")
	if err := os.WriteFile(path, []byte("old"), 0755); err != nil {
		t.Fatal(err)
	}
	calls := 0
	err := activate(path, []byte("new"), "1.2.3", func(expected string) error {
		calls++
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if calls == 1 {
			if string(b) != "new" || expected != "1.2.3" {
				t.Fatal("wrong candidate")
			}
			return errors.New("unhealthy")
		}
		if string(b) != "old" || expected != version {
			t.Fatal("previous version missing")
		}
		return nil
	})
	if err == nil || !strings.Contains(err.Error(), "previous panel restored") || calls != 2 {
		t.Fatalf("rollback: %v", err)
	}
	if err := activate(path, []byte("new"), "1.2.3", func(string) error { return nil }); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(path + ".previous")
	if err != nil || string(b) != "old" {
		t.Fatal("missing retained binary")
	}
}

func TestUpdatePreference(t *testing.T) {
	dir := t.TempDir()
	for _, step := range []struct {
		action   string
		expected bool
	}{{"", true}, {"false", false}, {"", false}, {"true", true}, {"true", true}} {
		if on, err := updatePreference(dir, step.action); err != nil || on != step.expected {
			t.Fatalf("%q: %v, %v", step.action, on, err)
		}
	}
	if _, err := updatePreference(dir, "yes"); err == nil {
		t.Fatal("unknown update action")
	}
}

func TestUpdateAttempt(t *testing.T) {
	path := filepath.Join(t.TempDir(), "last-attempt")
	if err := checkAttempt(path, "first", false); err != nil {
		t.Fatal(err)
	}
	if err := writeFile(path, []byte("first\n")); err != nil {
		t.Fatal(err)
	}
	if checkAttempt(path, "first", false) == nil {
		t.Fatal("automatic retry after failed activation")
	}
	if checkAttempt(path, "first", true) != nil || checkAttempt(path, "second", false) != nil {
		t.Fatal("expected manual retry and different package to be allowed")
	}
}
