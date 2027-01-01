//go:build linux

// This fixture runs only in the exact historical Workflow wfctl package.
// It exercises the real typed IaC loader and a pure DNS diff, never a provider API.
package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/GoCodeAlone/workflow/interfaces"
)

const namecheapCompatName = "workflow-plugin-namecheap"

// namecheapCompatCopy holds and verifies the separately observed input bytes.
func namecheapCompatCopy(t *testing.T, pathVar, hashVar, dest string, limit int64, mode os.FileMode) {
	t.Helper()
	path, digest := os.Getenv(pathVar), os.Getenv(hashVar)
	if !filepath.IsAbs(path) || filepath.Clean(path) != path || !regexp.MustCompile(`^[a-f0-9]{64}$`).MatchString(digest) {
		t.Fatalf("missing or invalid %s/%s custody", pathVar, hashVar)
	}
	canonical, err := filepath.EvalSymlinks(path)
	if err != nil || canonical != path {
		t.Fatalf("%s is not an exact physical path", pathVar)
	}
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > limit {
		t.Fatalf("%s is not a bounded regular input", pathVar)
	}
	in, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer in.Close()
	held, err := in.Stat()
	if err != nil || !os.SameFile(info, held) || held.Size() != info.Size() {
		t.Fatal("input identity changed")
	}
	out, err := os.OpenFile(dest, os.O_CREATE|os.O_EXCL|os.O_WRONLY, mode)
	if err != nil {
		t.Fatal(err)
	}
	hash := sha256.New()
	n, copyErr := io.Copy(io.MultiWriter(out, hash), io.LimitReader(in, limit+1))
	closeErr := out.Close()
	if copyErr != nil || closeErr != nil || n != info.Size() || fmt.Sprintf("%x", hash.Sum(nil)) != digest {
		t.Fatal("exact input bytes not proved")
	}
	after, err := in.Stat()
	if err != nil || !os.SameFile(held, after) || after.Size() != n {
		t.Fatal("held input identity changed")
	}
}

func TestNamecheapHistoricalIaCLoader(t *testing.T) {
	root := t.TempDir()
	t.Chdir(root)
	plugins := filepath.Join(root, "plugins")
	dir := filepath.Join(plugins, namecheapCompatName)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	namecheapCompatCopy(t, "NC_COMPAT_BINARY", "NC_COMPAT_BINARY_SHA256", filepath.Join(dir, namecheapCompatName), 1<<28, 0o700)
	manifest := filepath.Join(dir, "plugin.json")
	namecheapCompatCopy(t, "NC_COMPAT_MANIFEST", "NC_COMPAT_MANIFEST_SHA256", manifest, 1<<20, 0o600)
	raw, err := os.ReadFile(manifest)
	if err != nil {
		t.Fatal(err)
	}
	var declared struct {
		Name             string `json:"name"`
		Version          string `json:"version"`
		MinEngineVersion string `json:"minEngineVersion"`
	}
	if err := json.Unmarshal(raw, &declared); err != nil || declared.Name != namecheapCompatName || declared.Version != "0.0.1" || declared.MinEngineVersion != "0.60.6" {
		t.Fatal("wrong exact staged manifest or engine floor")
	}
	prior := currentInfraPluginDir
	currentInfraPluginDir = plugins
	t.Cleanup(func() { currentInfraPluginDir = prior })
	lock := func(digest string) {
		t.Helper()
		body := fmt.Sprintf("plugins:\n  %s:\n    sha256: %s\n", namecheapCompatName, digest)
		if err := os.WriteFile(filepath.Join(root, ".wfctl.yaml"), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	// SDK NewClient constructs only local state. These literal dummy values
	// are never used by an actual Namecheap request.
	cfg := map[string]any{"api_user": "fixture.invalid", "api_key": "not-a-real-key", "client_ip": "192.0.2.1"}
	refuse := func(config map[string]any, want string) {
		t.Helper()
		p, closer, err := discoverAndLoadIaCProvider(ctx, "namecheap", config)
		if closer != nil {
			_ = closer.Close()
		}
		if p != nil || closer != nil || err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("historical loader did not refuse %s", want)
		}
	}
	t.Run("wrong-pinned-hash", func(t *testing.T) {
		lock(strings.Repeat("0", 64))
		refuse(cfg, "integrity check failed")
	})
	lock(os.Getenv("NC_COMPAT_BINARY_SHA256"))
	t.Run("missing-initialize-config", func(t *testing.T) {
		refuse(map[string]any{}, "initialize provider")
	})
	provider, closer, err := discoverAndLoadIaCProvider(ctx, "namecheap", cfg)
	if err != nil || provider == nil || closer == nil {
		t.Fatalf("real typed historical IaC load failed: %v", err)
	}
	closed := false
	defer func() {
		if !closed {
			if err := closer.Close(); err != nil {
				t.Errorf("historical owner close: %v", err)
			}
		}
	}()
	if provider.Name() != "namecheap" || provider.Version() != "0.0.1" {
		t.Fatal("wrong real IaC runtime identity")
	}
	caps := provider.Capabilities()
	if len(caps) != 3 {
		t.Fatalf("wrong capabilities count: %d", len(caps))
	}
	want := map[string]bool{"infra.dns": true, "infra.dns_delegation": true, "infra.domain_transfer": true}
	for _, c := range caps {
		if !want[c.ResourceType] {
			t.Fatalf("unexpected capability %q", c.ResourceType)
		}
		delete(want, c.ResourceType)
		if _, err := provider.ResourceDriver(c.ResourceType); err != nil {
			t.Fatal(err)
		}
	}
	if len(want) != 0 {
		t.Fatal("missing IaC resource capability")
	}
	driver, err := provider.ResourceDriver("infra.dns")
	if err != nil {
		t.Fatal(err)
	}
	current := &interfaces.ResourceOutput{ProviderID: "old.invalid"}
	desired := interfaces.ResourceSpec{Name: "fixture", Type: "infra.dns", Config: map[string]any{
		"domain":  "new.invalid",
		"records": []any{map[string]any{"type": "A", "name": "@", "data": "192.0.2.3"}},
	}}
	t.Run("pure-resource-diff", func(t *testing.T) {
		got, err := driver.Diff(ctx, desired, current)
		if err != nil || got == nil || !got.NeedsReplace || len(got.Changes) != 1 || got.Changes[0].Path != "domain" || !got.Changes[0].ForceNew || got.Changes[0].Old != "old.invalid" || got.Changes[0].New != "new.invalid" {
			t.Fatalf("real historical typed replacement diff not proved: %v %v", got, err)
		}
	})
	t.Run("malformed-resource-refused", func(t *testing.T) {
		bad := desired
		bad.Config = map[string]any{"domain": "new.invalid"}
		got, err := driver.Diff(ctx, bad, current)
		if err == nil || got != nil || !strings.Contains(err.Error(), "missing required key 'records'") {
			t.Fatal("malformed whole-zone config was not rejected")
		}
	})
	// An ordinary RPC after close must fail, proving the retained old loader
	// actually shut down its process rather than leave a live provider.
	if err := closer.Close(); err != nil {
		t.Fatal(err)
	}
	closed = true
	if _, err := driver.Diff(ctx, desired, current); err == nil {
		t.Fatal("typed driver remained reachable after owner shutdown")
	}
}
