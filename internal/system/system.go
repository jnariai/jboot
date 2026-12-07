package system

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// System bundles what Steps need from the machine for one Run.
type System struct {
	Facts Facts
	Exec  Exec
	HTTP  *http.Client
	// TempDir holds downloads; the caller removes it at the end of the Run.
	TempDir string

	mu          sync.Mutex
	aptUpToDate bool
}

func New(f Facts, e Exec, tempDir string) *System {
	return &System{Facts: f, Exec: e, TempDir: tempDir, HTTP: &http.Client{Timeout: 5 * time.Minute}}
}

// Run is shorthand for s.Exec.Run.
func (s *System) Run(ctx context.Context, name string, args ...string) (Output, error) {
	return s.Exec.Run(ctx, Cmd{Name: name, Args: args})
}

// RunRoot runs a command as root.
func (s *System) RunRoot(ctx context.Context, name string, args ...string) (Output, error) {
	return s.Exec.Run(ctx, Cmd{Name: name, Args: args, Root: true})
}

// MissingPackages returns which of pkgs are not installed, in order.
func (s *System) MissingPackages(ctx context.Context, pkgs ...string) []string {
	var missing []string
	for _, p := range pkgs {
		out, err := s.Run(ctx, "dpkg-query", "-W", "-f=${db:Status-Status}", p)
		if err != nil || strings.TrimSpace(out.Stdout) != "installed" {
			missing = append(missing, p)
		}
	}
	return missing
}

// AptInstall installs pkgs, running `apt-get update` first at most once per
// Run (or again after InvalidateAptLists).
func (s *System) AptInstall(ctx context.Context, pkgs ...string) error {
	if len(pkgs) == 0 {
		return nil
	}
	if err := s.AptUpdate(ctx); err != nil {
		return err
	}
	args := append([]string{"install", "-y", "--no-install-recommends"}, pkgs...)
	_, err := s.Exec.Run(ctx, Cmd{Name: "apt-get", Args: args, Root: true, Env: aptEnv})
	return err
}

var aptEnv = []string{"DEBIAN_FRONTEND=noninteractive"}

// AptUpdate runs `apt-get update` unless it already ran in this Run (and
// InvalidateAptLists wasn't called since).
func (s *System) AptUpdate(ctx context.Context) error {
	s.mu.Lock()
	needUpdate := !s.aptUpToDate
	s.mu.Unlock()
	if !needUpdate {
		return nil
	}
	if _, err := s.Exec.Run(ctx, Cmd{Name: "apt-get", Args: []string{"update"}, Root: true, Env: aptEnv}); err != nil {
		return err
	}
	s.mu.Lock()
	s.aptUpToDate = true
	s.mu.Unlock()
	return nil
}

// InvalidateAptLists makes the next AptInstall run `apt-get update`, e.g.
// after adding a repository.
func (s *System) InvalidateAptLists() {
	s.mu.Lock()
	s.aptUpToDate = false
	s.mu.Unlock()
}

// WriteRootFile writes content to a root-owned path with the given mode.
func (s *System) WriteRootFile(ctx context.Context, path, content, mode string) error {
	tmp, err := os.CreateTemp(s.TempDir, "rootfile-*")
	if err != nil {
		return err
	}
	if _, err := tmp.WriteString(content); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	_, err = s.RunRoot(ctx, "install", "-D", "-m", mode, tmp.Name(), path)
	return err
}

// Download fetches url into a new file under TempDir and returns its path.
func (s *System) Download(ctx context.Context, url string) (string, error) {
	body, err := s.Get(ctx, url, nil)
	if err != nil {
		return "", err
	}
	defer body.Close()
	f, err := os.CreateTemp(s.TempDir, "dl-*-"+filepath.Base(url))
	if err != nil {
		return "", err
	}
	if _, err := io.Copy(f, body); err != nil {
		f.Close()
		return "", fmt.Errorf("download %s: %w", url, err)
	}
	return f.Name(), f.Close()
}

// Get performs an HTTP GET and returns the body of a 200 response.
func (s *System) Get(ctx context.Context, url string, header http.Header) (io.ReadCloser, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	for k, v := range header {
		req.Header[k] = v
	}
	req.Header.Set("User-Agent", "jboot")
	resp, err := s.HTTP.Do(req)
	if err != nil {
		return nil, fmt.Errorf("download %s: %w", url, err)
	}
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		return nil, fmt.Errorf("download %s: %s", url, resp.Status)
	}
	return resp.Body, nil
}

// Path returns a path under the user's home directory.
func (s *System) Path(elem ...string) string {
	return filepath.Join(append([]string{s.Facts.Home}, elem...)...)
}
