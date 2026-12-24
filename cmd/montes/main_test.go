package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestResolveVersion(t *testing.T) {
	orig := version
	defer func() { version = orig }()
	version = " 0.2.0 "
	if got := resolveVersion(); got != "0.2.0" {
		t.Fatalf("resolveVersion() = %q, want 0.2.0", got)
	}
	version = ""
	if got := resolveVersion(); got == "" {
		t.Fatal("resolveVersion() returned an empty fallback")
	}
}

func readRepoFile(t *testing.T, parts ...string) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(append([]string{"..", ".."}, parts...)...))
	if err != nil {
		t.Fatal(err)
	}
	return strings.ReplaceAll(string(raw), "\r\n", "\n")
}

// workflowStep returns the body of a named step, or "" when it is absent.
func workflowStep(workflow, name string) string {
	_, rest, _ := strings.Cut(workflow, "- name: "+name+"\n")
	body, _, _ := strings.Cut(rest, "- name:")
	body, _, _ = strings.Cut(body, "\n  release:")
	return strings.TrimSpace(body)
}

func TestReleaseVerifiesWhatCIVerifies(t *testing.T) {
	ci := readRepoFile(t, ".github", "workflows", "ci.yml")
	release := readRepoFile(t, ".github", "workflows", "release.yml")
	verify, publish, found := strings.Cut(release, "\n  release:")
	if !found || !strings.Contains(publish, "needs: verify") || strings.Contains(verify, "contents: write") {
		t.Fatal("release must depend on a separate read-only verify job")
	}
	for _, step := range []string{"Format check", "Vet", "Test with race detector", "Compile Windows test binaries for all packages", "Cross-compile all release targets"} {
		want := workflowStep(ci, step)
		if want == "" || workflowStep(verify, step) != want {
			t.Errorf("release verify must run the CI step %q", step)
		}
	}
	if !strings.Contains(publish, "6204505950b4ea073865b311a382455fb8e9cbb24aa61c9e1cc9542f2c2532ea") || !strings.Contains(publish, "version: v2.20.6") {
		t.Error("GoReleaser is not pinned by version and digest")
	}
}

func TestModuleAndDocsContracts(t *testing.T) {
	mod := readRepoFile(t, "go.mod")
	if !strings.Contains(mod, "\ngo 1.24\n") || strings.Contains(mod, "require") {
		t.Errorf("go.mod must declare go 1.24 without dependencies:\n%s", mod)
	}
	docs := readRepoFile(t, "docs", "reforma-digital-README.md")
	if n := strings.Count(docs, "\n"); n < 45 || n > 58 {
		t.Errorf("Spanish docs have %d lines, want 45 to 58", n)
	}
	for _, want := range []string{"natura2000-cli", "IEPNB / MITECO", "https://creativecommons.org/licenses/by/4.0/", "https://iepnb.gob.es/aviso-legal"} {
		for name, text := range map[string]string{"README.md": readRepoFile(t, "README.md"), "Spanish docs": docs} {
			if !strings.Contains(text, want) {
				t.Errorf("%s does not mention %s", name, want)
			}
		}
	}
}
