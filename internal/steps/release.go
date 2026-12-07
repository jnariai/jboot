package steps

import (
	"archive/tar"
	"bufio"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"
	"unicode"

	"github.com/jnariai/jboot/internal/step"
	"github.com/jnariai/jboot/internal/system"
)

// githubAPI is the GitHub REST API base URL.
const githubAPI = "https://api.github.com"

// Release is a Step that installs a tool's latest GitHub release binary into
// ~/.local/bin. lazygit, lazydocker and lazysail are instances.
type Release struct {
	sys  *system.System
	info step.Info
	repo string // e.g. "jesseduffield/lazygit"
	tool string // binary name inside the archive and in ~/.local/bin
	// followUps, when set, are the Follow-ups after the tool is installed
	// (updated is false) or updated to a new release (updated is true).
	followUps func(updated bool) []string
	// api is the GitHub API base URL; empty means githubAPI. Tests point it
	// at an httptest.Server.
	api string
}

func lazydocker(sys *system.System) Release {
	return Release{sys: sys, repo: "jesseduffield/lazydocker", tool: "lazydocker", info: step.Info{
		ID: "lazydocker", Title: "lazydocker", Requires: []string{"docker"}, Group: groupDocker,
		Description: "terminal UI for Docker",
	}}
}

func lazygit(sys *system.System) Release {
	return Release{sys: sys, repo: "jesseduffield/lazygit", tool: "lazygit", info: step.Info{
		ID: "lazygit", Title: "lazygit", Requires: []string{"base"}, Group: groupGit,
		Description: "terminal UI for git",
	}}
}

// lazysailFirstRun and lazysailProxy are lazysail's Follow-ups: its HTTPS
// proxy and certificate are set up by lazysail itself, not by jboot.
const (
	lazysailFirstRun = "Run `lazysail proxy up` then `lazysail trust` once to serve your Sail apps at https://<app>.test"
	lazysailProxy    = "Run `lazysail proxy up` so a running lazysail proxy picks up the new version"
)

func lazysail(sys *system.System) Release {
	return Release{sys: sys, repo: "jnariai/lazysail", tool: "lazysail",
		info: step.Info{
			ID: "lazysail", Title: "lazysail", Requires: []string{"docker"}, Group: groupDocker,
			Description: "Laravel Sail UI, apps at https://<app>.test (WSL2)",
		},
		followUps: func(updated bool) []string {
			if updated {
				return []string{lazysailProxy}
			}
			return []string{lazysailFirstRun}
		},
	}
}

func (r Release) Info() step.Info { return r.info }

// release is the part of GitHub's release JSON that jboot reads.
type release struct {
	Tag    string  `json:"tag_name"`
	Assets []asset `json:"assets"`
}

type asset struct {
	Name string `json:"name"`
	URL  string `json:"browser_download_url"`
}

func (r Release) Run(ctx context.Context, env step.Env) step.Report {
	t := newTracker(env)
	t.stage("checking the latest " + r.tool + " release")
	rel, err := r.latest(ctx)
	if err != nil {
		return t.done(err)
	}
	version := strings.TrimPrefix(rel.Tag, "v")
	archive, sums, err := r.pick(rel)
	if err != nil {
		return t.done(err)
	}

	bin := r.sys.Path(".local", "bin", r.tool)
	msg := "install " + r.tool + " " + version
	updated := false
	if out, err := r.sys.Run(ctx, bin, "--version"); err == nil {
		if hasVersion(out.Stdout, version) {
			t.stage(r.tool + " " + version + " is already installed")
			return t.done(nil)
		}
		msg, updated = "update "+r.tool+" to "+version, true
	}
	if err := t.do(msg, func() error { return r.install(ctx, archive, sums, bin) }); err != nil {
		return t.done(err)
	}
	if r.followUps != nil {
		for _, f := range r.followUps(updated) {
			t.followUp(f)
		}
	}
	return t.done(nil)
}

// latest asks the GitHub API for the repo's latest release, with GITHUB_TOKEN
// as a bearer token when set (to avoid rate limits).
func (r Release) latest(ctx context.Context) (release, error) {
	api := r.api
	if api == "" {
		api = githubAPI
	}
	h := http.Header{"Accept": {"application/vnd.github+json"}}
	if tok := os.Getenv("GITHUB_TOKEN"); tok != "" {
		h.Set("Authorization", "Bearer "+tok)
	}
	body, err := r.sys.Get(ctx, api+"/repos/"+r.repo+"/releases/latest", h)
	if err != nil {
		return release{}, fmt.Errorf("couldn't look up the latest %s release: %w", r.tool, err)
	}
	defer body.Close()
	var rel release
	if err := json.NewDecoder(body).Decode(&rel); err != nil {
		return release{}, fmt.Errorf("couldn't read the latest %s release: %w", r.tool, err)
	}
	if rel.Tag == "" {
		return release{}, fmt.Errorf("the latest %s release has no tag", r.tool)
	}
	return rel, nil
}

// archNames are the names releases use for each CPU type: lazygit and
// lazydocker say x86_64, GoReleaser's default (lazysail) says amd64.
var archNames = map[string][]string{"amd64": {"x86_64", "amd64"}, "arm64": {"arm64"}}

// pick finds the tool's Linux .tar.gz asset for this machine's CPU type and
// the release's checksums.txt. Names are matched case-insensitively
// (lazydocker says "Linux", lazygit "linux") and must start with the tool's
// name, so an archive of another binary is never picked.
func (r Release) pick(rel release) (archive, sums asset, err error) {
	arch := r.sys.Facts.Arch
	for _, a := range rel.Assets {
		name := strings.ToLower(a.Name)
		if a.Name == "checksums.txt" {
			sums = a
			continue
		}
		if !strings.HasPrefix(name, r.tool+"_") {
			continue
		}
		for _, n := range archNames[arch] {
			if strings.HasSuffix(name, "_linux_"+n+".tar.gz") {
				archive = a
			}
		}
	}
	switch {
	case archive.Name == "":
		return archive, sums, fmt.Errorf("%s %s has no linux/%s .tar.gz download", r.tool, rel.Tag, arch)
	case sums.Name == "":
		return archive, sums, fmt.Errorf("%s %s has no checksums.txt to verify the download", r.tool, rel.Tag)
	}
	return archive, sums, nil
}

// install downloads the archive and checksums.txt, verifies the SHA-256 and
// extracts only the binary to bin with mode 0755.
func (r Release) install(ctx context.Context, archive, sums asset, bin string) error {
	sumsFile, err := r.sys.Download(ctx, sums.URL)
	if err != nil {
		return err
	}
	want, err := checksumFor(sumsFile, archive.Name)
	if err != nil {
		return err
	}
	file, err := r.sys.Download(ctx, archive.URL)
	if err != nil {
		return err
	}
	got, err := sha256File(file)
	if err != nil {
		return err
	}
	if !strings.EqualFold(got, want) {
		return fmt.Errorf("checksum mismatch for %s: the download may be corrupt or tampered with", archive.Name)
	}
	return extractBinary(file, r.tool, bin)
}

// checksumFor reads a `sha256sum`-style file and returns name's hash.
func checksumFor(sumsFile, name string) (string, error) {
	f, err := os.Open(sumsFile)
	if err != nil {
		return "", err
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		fields := strings.Fields(sc.Text())
		if len(fields) == 2 && strings.TrimPrefix(fields[1], "*") == name {
			return fields[0], nil
		}
	}
	if err := sc.Err(); err != nil {
		return "", err
	}
	return "", fmt.Errorf("checksums.txt has no entry for %s", name)
}

func sha256File(name string) (string, error) {
	f, err := os.Open(name)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// extractBinary copies the regular file named tool (at any depth) from the
// .tar.gz archive to dst, atomically and with mode 0755. dst's directory is
// created only once the binary is found.
func extractBinary(archive, tool, dst string) error {
	f, err := os.Open(archive)
	if err != nil {
		return err
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return fmt.Errorf("read %s: %w", filepath.Base(archive), err)
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return fmt.Errorf("the archive has no %s binary", tool)
		}
		if err != nil {
			return fmt.Errorf("read %s: %w", filepath.Base(archive), err)
		}
		if hdr.Typeflag == tar.TypeReg && path.Base(hdr.Name) == tool {
			if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
				return err
			}
			return writeAtomic(dst, tr, 0o755)
		}
	}
}

// hasVersion reports whether `<tool> --version` output mentions version as a
// whole word, so 0.44.1 doesn't match 0.44.10.
func hasVersion(out, version string) bool {
	words := strings.FieldsFunc(out, func(c rune) bool {
		return !unicode.IsLetter(c) && !unicode.IsDigit(c) && !strings.ContainsRune(".-+", c)
	})
	for _, w := range words {
		if strings.TrimSuffix(strings.TrimPrefix(w, "v"), ".") == version {
			return true
		}
	}
	return false
}
