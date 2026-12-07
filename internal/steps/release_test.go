package steps

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/jnariai/jboot/internal/step"
	"github.com/jnariai/jboot/internal/system"
	"github.com/jnariai/jboot/internal/system/systemtest"
)

// releaseServer fakes the GitHub API and release downloads.
type releaseServer struct {
	*httptest.Server
	mu       sync.Mutex
	files    map[string][]byte // download name → content
	assets   []string          // asset names listed in the release
	tag      string
	status   int // API status; 0 means 200
	requests []string
	auth     []string
}

func tarGz(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for name, body := range files {
		if err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0o644, Size: int64(len(body)), Typeflag: tar.TypeReg}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func sha(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

// newReleaseServer serves lazygit v0.44.1 for both CPU types, each archive
// holding the binary "lazygit-<arch>" plus a README, and a matching
// checksums.txt.
func newReleaseServer(t *testing.T) *releaseServer {
	s := &releaseServer{tag: "v0.44.1", files: map[string][]byte{}}
	var sums strings.Builder
	for _, arch := range []string{"x86_64", "arm64"} {
		name := "lazygit_0.44.1_Linux_" + arch + ".tar.gz"
		s.files[name] = tarGz(t, map[string]string{"README.md": "readme", "lazygit": "lazygit-" + arch, "LICENSE": "mit"})
		fmt.Fprintf(&sums, "%s  %s\n", sha(s.files[name]), name)
		s.assets = append(s.assets, name)
	}
	s.files["lazygit_0.44.1_Darwin_x86_64.tar.gz"] = []byte("mac")
	s.files["checksums.txt"] = []byte(sums.String())
	s.assets = append(s.assets, "lazygit_0.44.1_Darwin_x86_64.tar.gz", "checksums.txt")

	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.requests = append(s.requests, r.URL.Path)
		s.auth = append(s.auth, r.Header.Get("Authorization"))
		if r.URL.Path == "/repos/jesseduffield/lazygit/releases/latest" {
			if s.status != 0 {
				w.WriteHeader(s.status)
				return
			}
			rel := release{Tag: s.tag}
			for _, a := range s.assets {
				rel.Assets = append(rel.Assets, asset{Name: a, URL: s.URL + "/dl/" + a})
			}
			json.NewEncoder(w).Encode(rel)
			return
		}
		if b, ok := s.files[strings.TrimPrefix(r.URL.Path, "/dl/")]; ok {
			w.Write(b)
			return
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(s.Close)
	return s
}

func (s *releaseServer) downloads() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	var d []string
	for _, p := range s.requests {
		if name, ok := strings.CutPrefix(p, "/dl/"); ok {
			d = append(d, name)
		}
	}
	return d
}

type releaseHarness struct {
	srv    *releaseServer
	fake   *systemtest.Exec
	home   string
	step   Release
	stages []string
}

func newReleaseHarness(t *testing.T) *releaseHarness {
	t.Setenv("GITHUB_TOKEN", "")
	h := &releaseHarness{srv: newReleaseServer(t), fake: &systemtest.Exec{}, home: t.TempDir()}
	sys := system.New(system.Facts{Home: h.home, Arch: "amd64"}, h.fake, t.TempDir())
	h.step = lazygit(sys)
	h.step.api = h.srv.URL
	h.fake.On(h.bin()+" --version", systemtest.Result{Err: "exec: no such file or directory"})
	return h
}

func (h *releaseHarness) bin() string { return filepath.Join(h.home, ".local", "bin", "lazygit") }

func (h *releaseHarness) run(dryRun bool) step.Report {
	return h.step.Run(context.Background(), step.Env{DryRun: dryRun, Stage: func(s string) { h.stages = append(h.stages, s) }})
}

func TestRelease(t *testing.T) {
	tests := []struct {
		name         string
		setup        func(h *releaseHarness)
		dryRun       bool
		wantOutcome  step.Outcome
		wantDetail   string // substring
		wantStage    string // one of the stages
		wantBin      string // content of ~/.local/bin/lazygit; "" means absent
		wantDownload []string
	}{
		{
			name:         "fresh install on amd64",
			wantOutcome:  step.Done,
			wantStage:    "install lazygit 0.44.1",
			wantBin:      "lazygit-x86_64",
			wantDownload: []string{"checksums.txt", "lazygit_0.44.1_Linux_x86_64.tar.gz"},
		},
		{
			name:         "fresh install on arm64",
			setup:        func(h *releaseHarness) { h.step.sys.Facts.Arch = "arm64" },
			wantOutcome:  step.Done,
			wantBin:      "lazygit-arm64",
			wantDownload: []string{"checksums.txt", "lazygit_0.44.1_Linux_arm64.tar.gz"},
		},
		{
			name: "lower-case linux in the asset name",
			setup: func(h *releaseHarness) {
				name := "lazygit_0.44.1_linux_x86_64.tar.gz"
				h.srv.files[name] = tarGz(t, map[string]string{"lazygit": "lower"})
				h.srv.files["checksums.txt"] = []byte(sha(h.srv.files[name]) + "  " + name + "\n")
				h.srv.assets = []string{"lazygit_0.44.1_darwin_x86_64.tar.gz", name, "checksums.txt"}
			},
			wantOutcome:  step.Done,
			wantBin:      "lower",
			wantDownload: []string{"checksums.txt", "lazygit_0.44.1_linux_x86_64.tar.gz"},
		},
		{
			name: "amd64 in the asset name (GoReleaser's default)",
			setup: func(h *releaseHarness) {
				name := "lazygit_0.44.1_linux_amd64.tar.gz"
				h.srv.files[name] = tarGz(t, map[string]string{"lazygit": "goreleaser"})
				h.srv.files["checksums.txt"] = []byte(sha(h.srv.files[name]) + "  " + name + "\n")
				h.srv.assets = []string{"lazygit_0.44.1_linux_arm64.tar.gz", name, "checksums.txt"}
			},
			wantOutcome:  step.Done,
			wantBin:      "goreleaser",
			wantDownload: []string{"checksums.txt", "lazygit_0.44.1_linux_amd64.tar.gz"},
		},
		{
			name: "another tool's archive is never picked",
			setup: func(h *releaseHarness) {
				h.srv.assets = []string{"lazydomain_0.44.1_linux_amd64.tar.gz", "checksums.txt"}
			},
			wantOutcome: step.Failed,
			wantDetail:  "lazygit v0.44.1 has no linux/amd64 .tar.gz download",
		},
		{
			name: "same version is Already Done with no download",
			setup: func(h *releaseHarness) {
				h.fake.On(h.bin()+" --version", systemtest.Result{Stdout: "commit=abc, build date=2024, build source=binaryRelease, version=0.44.1, os=linux, arch=amd64\n"})
			},
			wantOutcome: step.AlreadyDone,
			wantStage:   "lazygit 0.44.1 is already installed",
		},
		{
			name: "older version is updated",
			setup: func(h *releaseHarness) {
				h.fake.On(h.bin()+" --version", systemtest.Result{Stdout: "version=0.44.0, os=linux\n"})
			},
			wantOutcome:  step.Done,
			wantStage:    "update lazygit to 0.44.1",
			wantBin:      "lazygit-x86_64",
			wantDownload: []string{"checksums.txt", "lazygit_0.44.1_Linux_x86_64.tar.gz"},
		},
		{
			name: "checksum mismatch",
			setup: func(h *releaseHarness) {
				h.srv.files["checksums.txt"] = []byte(strings.Repeat("0", 64) + "  lazygit_0.44.1_Linux_x86_64.tar.gz\n")
			},
			wantOutcome:  step.Failed,
			wantDetail:   "checksum mismatch for lazygit_0.44.1_Linux_x86_64.tar.gz",
			wantDownload: []string{"checksums.txt", "lazygit_0.44.1_Linux_x86_64.tar.gz"},
		},
		{
			name: "checksums.txt without the archive",
			setup: func(h *releaseHarness) {
				h.srv.files["checksums.txt"] = []byte(strings.Repeat("0", 64) + "  other.tar.gz\n")
			},
			wantOutcome:  step.Failed,
			wantDetail:   "checksums.txt has no entry for lazygit_0.44.1_Linux_x86_64.tar.gz",
			wantDownload: []string{"checksums.txt"},
		},
		{
			name: "missing asset for this CPU type",
			setup: func(h *releaseHarness) {
				h.step.sys.Facts.Arch = "arm64"
				h.srv.assets = []string{"lazygit_0.44.1_Linux_x86_64.tar.gz", "checksums.txt"}
			},
			wantOutcome: step.Failed,
			wantDetail:  "lazygit v0.44.1 has no linux/arm64 .tar.gz download",
		},
		{
			name:        "missing checksums.txt",
			setup:       func(h *releaseHarness) { h.srv.assets = []string{"lazygit_0.44.1_Linux_x86_64.tar.gz"} },
			wantOutcome: step.Failed,
			wantDetail:  "no checksums.txt",
		},
		{
			name: "archive without the binary",
			setup: func(h *releaseHarness) {
				name := "lazygit_0.44.1_Linux_x86_64.tar.gz"
				h.srv.files[name] = tarGz(t, map[string]string{"README.md": "readme", "lazygit.sh": "no"})
				h.srv.files["checksums.txt"] = []byte(sha(h.srv.files[name]) + "  " + name + "\n")
			},
			wantOutcome:  step.Failed,
			wantDetail:   "the archive has no lazygit binary",
			wantDownload: []string{"checksums.txt", "lazygit_0.44.1_Linux_x86_64.tar.gz"},
		},
		{
			name:        "API error",
			setup:       func(h *releaseHarness) { h.srv.status = http.StatusForbidden },
			wantOutcome: step.Failed,
			wantDetail:  "couldn't look up the latest lazygit release",
		},
		{
			name:        "dry run downloads and writes nothing",
			dryRun:      true,
			wantOutcome: step.Done,
			wantDetail:  "dry run",
			wantStage:   "would install lazygit 0.44.1",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := newReleaseHarness(t)
			if tt.setup != nil {
				tt.setup(h)
			}
			before := snapshot(t, h.home)
			rep := h.run(tt.dryRun)
			if rep.Outcome != tt.wantOutcome || !strings.Contains(rep.Detail, tt.wantDetail) {
				t.Fatalf("report = %+v, want %v with detail %q", rep, tt.wantOutcome, tt.wantDetail)
			}
			if tt.wantStage != "" && !slices.Contains(h.stages, tt.wantStage) {
				t.Errorf("stages = %q, want %q among them", h.stages, tt.wantStage)
			}
			if got := h.srv.downloads(); !reflect.DeepEqual(got, tt.wantDownload) {
				t.Errorf("downloads = %q, want %q", got, tt.wantDownload)
			}
			b, err := os.ReadFile(h.bin())
			switch {
			case tt.wantBin == "":
				if err == nil {
					t.Errorf("~/.local/bin/lazygit was written: %q", b)
				}
				if tt.wantOutcome != step.Done || tt.dryRun {
					if after := snapshot(t, h.home); !reflect.DeepEqual(after, before) {
						t.Errorf("$HOME changed:\nbefore %v\nafter  %v", before, after)
					}
				}
			case err != nil:
				t.Fatal(err)
			case string(b) != tt.wantBin:
				t.Errorf("binary = %q, want %q", b, tt.wantBin)
			default:
				fi, _ := os.Stat(h.bin())
				if fi.Mode().Perm() != 0o755 {
					t.Errorf("mode = %v, want 0755", fi.Mode().Perm())
				}
				leftovers, _ := filepath.Glob(filepath.Join(filepath.Dir(h.bin()), ".*"))
				if len(leftovers) != 0 {
					t.Errorf("temp files left in ~/.local/bin: %v", leftovers)
				}
			}
		})
	}
}

func TestReleaseRerunIsAlreadyDone(t *testing.T) {
	h := newReleaseHarness(t)
	if rep := h.run(false); rep.Outcome != step.Done {
		t.Fatalf("first run = %+v", rep)
	}
	h.fake.On(h.bin()+" --version", systemtest.Result{Stdout: "version=0.44.1, os=linux"})
	n := len(h.srv.downloads())
	if rep := h.run(false); rep.Outcome != step.AlreadyDone {
		t.Fatalf("second run = %+v", rep)
	}
	if len(h.srv.downloads()) != n {
		t.Errorf("second run downloaded: %v", h.srv.downloads()[n:])
	}
}

func TestReleaseGitHubToken(t *testing.T) {
	for _, tok := range []string{"", "secret"} {
		h := newReleaseHarness(t)
		t.Setenv("GITHUB_TOKEN", tok)
		h.run(true)
		want := ""
		if tok != "" {
			want = "Bearer " + tok
		}
		if len(h.srv.auth) != 1 || h.srv.auth[0] != want {
			t.Errorf("GITHUB_TOKEN=%q: Authorization headers = %q, want [%q]", tok, h.srv.auth, want)
		}
	}
}

func TestReleaseInfo(t *testing.T) {
	for _, tt := range []struct {
		r          Release
		id, req    string
		repo, tool string
	}{
		{lazygit(nil), "lazygit", "base", "jesseduffield/lazygit", "lazygit"},
		{lazydocker(nil), "lazydocker", "docker", "jesseduffield/lazydocker", "lazydocker"},
	} {
		info := tt.r.Info()
		if info.ID != tt.id || !reflect.DeepEqual(info.Requires, []string{tt.req}) || tt.r.repo != tt.repo || tt.r.tool != tt.tool || tt.r.api != "" {
			t.Errorf("%s: info %+v repo %q tool %q api %q", tt.id, info, tt.r.repo, tt.r.tool, tt.r.api)
		}
	}
}

func TestExtractBinaryInSubdirectory(t *testing.T) {
	dir := t.TempDir()
	archive := filepath.Join(dir, "a.tar.gz")
	if err := os.WriteFile(archive, tarGz(t, map[string]string{"lazydocker_0.24.1/lazydocker": "bin"}), 0o644); err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(dir, "lazydocker")
	if err := extractBinary(archive, "lazydocker", dst); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(dst); string(b) != "bin" {
		t.Errorf("extracted %q", b)
	}
}

func TestHasVersion(t *testing.T) {
	tests := []struct {
		out, version string
		want         bool
	}{
		{"commit=abc, build date=x, version=0.44.1, os=linux", "0.44.1", true},
		{"Version: 0.24.1\nDate: 2024\n", "0.24.1", true},
		{"lazygit v0.44.1.", "0.44.1", true},
		{"version=0.44.10, os=linux", "0.44.1", false},
		{"version=10.44.1", "0.44.1", false},
		{"version=0.44.1-rc1", "0.44.1", false},
		{"version=0.44.1-rc1", "0.44.1-rc1", true},
		{"", "0.44.1", false},
	}
	for _, tt := range tests {
		if got := hasVersion(tt.out, tt.version); got != tt.want {
			t.Errorf("hasVersion(%q, %q) = %t, want %t", tt.out, tt.version, got, tt.want)
		}
	}
}

func TestReleaseFollowUps(t *testing.T) {
	followUps := func(updated bool) []string { return []string{fmt.Sprint("updated=", updated)} }
	tests := []struct {
		name    string
		version string // `lazygit --version` output; "" means not installed
		dryRun  bool
		want    []string
	}{
		{name: "fresh install", want: []string{"updated=false"}},
		{name: "update", version: "version=0.44.0", want: []string{"updated=true"}},
		{name: "already installed", version: "version=0.44.1"},
		{name: "dry run", dryRun: true, want: []string{"updated=false"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := newReleaseHarness(t)
			h.step.followUps = followUps
			if tt.version != "" {
				h.fake.On(h.bin()+" --version", systemtest.Result{Stdout: tt.version})
			}
			if rep := h.run(tt.dryRun); !reflect.DeepEqual(rep.FollowUps, tt.want) {
				t.Errorf("FollowUps = %q, want %q", rep.FollowUps, tt.want)
			}
		})
	}
}

func TestLazysailFollowUps(t *testing.T) {
	r := lazysail(nil)
	if r.repo != "jnariai/lazysail" || r.tool != "lazysail" || !slices.Equal(r.Info().Requires, []string{"docker"}) {
		t.Errorf("lazysail = %+v", r)
	}
	if got := r.followUps(false); !slices.Equal(got, []string{lazysailFirstRun}) {
		t.Errorf("first install: %q", got)
	}
	if got := r.followUps(true); !slices.Equal(got, []string{lazysailProxy}) {
		t.Errorf("update: %q", got)
	}
}
