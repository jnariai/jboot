package steps

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/jnariai/jboot/internal/system"
)

// aptRepo is an extra apt repository a Step adds: a signing key in
// /etc/apt/keyrings and a deb822 sources file that points at it.
type aptRepo struct {
	name    string // for messages, e.g. "Docker's"
	key     string // e.g. /etc/apt/keyrings/docker.asc
	keyURL  string
	sources string // e.g. /etc/apt/sources.list.d/docker.sources
	content string // the sources file
}

// deb822 is a sources file with one stanza.
func deb822(uri, suite, component, arch, key string) string {
	s := fmt.Sprintf("Types: deb\nURIs: %s\nSuites: %s\nComponents: %s\n", uri, suite, component)
	if arch != "" {
		s += "Architectures: " + arch + "\n"
	}
	return s + "Signed-By: " + key + "\n"
}

// ensure puts the repository in place. The key is downloaded only when it's
// missing; the sources file is rewritten only when its content differs.
// root is prepended to every path ("" means "/"), for tests. It reports
// whether it changed anything; any change makes the next AptInstall run
// `apt-get update` first.
func (r aptRepo) ensure(ctx context.Context, t *tracker, sys *system.System, root string) (bool, error) {
	t.stage("checking " + r.name + " apt repository")
	changed := false
	keyPath := filepath.Join(root, r.key)
	key, err := readOptional(keyPath)
	if err != nil {
		return false, err
	}
	if strings.TrimSpace(key) == "" {
		if err := t.do("add "+r.name+" signing key to "+r.key, func() error {
			file, err := sys.Download(ctx, r.keyURL)
			if err != nil {
				return err
			}
			_, err = sys.RunRoot(ctx, "install", "-D", "-m", "0644", file, keyPath)
			return err
		}); err != nil {
			return false, err
		}
		sys.InvalidateAptLists()
		changed = true
	}

	sourcesPath := filepath.Join(root, r.sources)
	have, err := readOptional(sourcesPath)
	if err != nil {
		return changed, err
	}
	if have == r.content {
		return changed, nil
	}
	if err := t.do("write "+r.sources, func() error {
		return sys.WriteRootFile(ctx, sourcesPath, r.content, "0644")
	}); err != nil {
		return changed, err
	}
	sys.InvalidateAptLists()
	return true, nil
}
