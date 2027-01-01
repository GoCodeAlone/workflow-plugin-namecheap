package manifest_test

import (
	"os"
	"strings"
	"testing"
)

// Public Go module builds must not use the release credential as a module
// transport or silently fall back to private VCS resolution.
func TestPublicModuleBuildBoundary(t *testing.T) {
	read := func(path string) string {
		t.Helper()
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}
	for _, path := range []string{".github/workflows/ci.yml", ".github/workflows/release.yml"} {
		t.Run(path, func(t *testing.T) {
			body := read(path)
			for _, forbidden := range []string{"RELEASES_TOKEN", "insteadOf", "GONOSUMCHECK", "github.com/GoCodeAlone/*", "persist-credentials: true", "go-version-file:"} {
				if strings.Contains(body, forbidden) {
					t.Errorf("public Go workflow contains forbidden credential transport %q", forbidden)
				}
			}
			for _, required := range []string{
				"GOENV: 'off'", "GOWORK: 'off'", "GOAUTH: 'off'",
				"GOTOOLCHAIN: local", "go-version: '1.27.5'",
				"GOPROXY: https://proxy.golang.org", "GOSUMDB: sum.golang.org",
				"GOPRIVATE: ''", "GONOPROXY: none", "GONOSUMDB: none",
				"GOVCS: '*:off'", "GOFLAGS: -mod=readonly",
				"persist-credentials: false", "cache: false",
				"go mod download", "go list -m -mod=readonly all", "go mod verify",
				"git diff --exit-code -- go.mod go.sum",
			} {
				if !strings.Contains(body, required) {
					t.Errorf("public Go workflow missing %q", required)
				}
			}
		})
	}
	t.Run("goreleaser", func(t *testing.T) {
		body := read(".goreleaser.yaml")
		for _, forbidden := range []string{"GOPRIVATE", "GONOSUM", "GONOPROXY", "GOPROXY", "GOAUTH", "GOVCS", "insteadOf"} {
			if strings.Contains(body, forbidden) {
				t.Errorf("GoReleaser overrides public Go resolution with %q", forbidden)
			}
		}
		if !strings.Contains(body, "CGO_ENABLED=0") {
			t.Fatal("existing native build mode missing")
		}
	})
	t.Run("existing qualification", func(t *testing.T) {
		ci := read(".github/workflows/ci.yml")
		for _, required := range []string{"go vet ./...", "go test ./... -race -count=1", "go build -mod=readonly -o \"$RUNNER_TEMP/namecheap-ci\" ./cmd/workflow-plugin-namecheap"} {
			if !strings.Contains(ci, required) {
				t.Errorf("missing ordinary compile/test %q", required)
			}
		}
		release := read(".github/workflows/release.yml")
		for _, required := range []string{
			"fetch-depth: 0", "GoCodeAlone/setup-wfctl@526e23ee7d3cae9ba8ba09d87090879e04c7aab2",
			"wfctl plugin validate-contract --for-publish", "goreleaser/goreleaser-action@5daf1e915a5f0af01ddbcd89a43b8061ff4f1a89",
			"wfctl plugin verify-capabilities", "GITHUB_TOKEN: ${{ secrets.GITHUB_TOKEN }}",
			"token: ${{ secrets.repo_dispatch_token }}", "event-type: plugin-release",
			"gh release edit",
		} {
			if !strings.Contains(release, required) {
				t.Errorf("missing existing release owner operation %q", required)
			}
		}
	})
}
