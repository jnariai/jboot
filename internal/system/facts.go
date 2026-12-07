// Package system is jboot's contact with the machine: what it is (Facts),
// how commands run (Runner), sudo and logging. Steps depend on it; it knows
// nothing about Steps.
package system

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/user"
	"runtime"
	"strconv"
	"strings"
)

// Facts describes the machine jboot is running on.
type Facts struct {
	OSID       string // os-release ID, e.g. "ubuntu"
	VersionID  string // e.g. "24.04"
	Codename   string // e.g. "noble"
	PrettyName string
	HasApt     bool
	WSL        bool
	Systemd    bool
	Container  bool
	Root       bool
	HasSudo    bool
	Arch       string // "amd64" or "arm64"
	User       string
	Home       string
}

// Detect reads the Facts of the current machine.
func Detect() (Facts, error) {
	f := Facts{Arch: runtime.GOARCH}

	osr, err := readOSRelease("/etc/os-release")
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return f, err
	}
	f.setOSRelease(osr)

	_, aptErr := exec.LookPath("apt-get")
	f.HasApt = aptErr == nil
	_, sudoErr := exec.LookPath("sudo")
	f.HasSudo = sudoErr == nil

	f.WSL = exists("/proc/sys/fs/binfmt_misc/WSLInterop") || os.Getenv("WSL_DISTRO_NAME") != ""
	f.Systemd = exists("/run/systemd/system")
	f.Container = exists("/.dockerenv") || exists("/run/.containerenv")
	f.Root = os.Geteuid() == 0

	u, err := user.Current()
	if err != nil {
		return f, fmt.Errorf("who am I: %w", err)
	}
	f.User = u.Username
	f.Home = os.Getenv("HOME")
	if f.Home == "" {
		f.Home = u.HomeDir
	}
	return f, nil
}

// setOSRelease fills the distro fields from /etc/os-release values. Ubuntu
// derivatives set UBUNTU_CODENAME, which is what Ubuntu apt repos are keyed by.
func (f *Facts) setOSRelease(osr map[string]string) {
	f.OSID = osr["ID"]
	f.VersionID = osr["VERSION_ID"]
	f.PrettyName = osr["PRETTY_NAME"]
	f.Codename = osr["VERSION_CODENAME"]
	if c := osr["UBUNTU_CODENAME"]; c != "" {
		f.Codename = c
	}
}

// Preflight decides whether jboot may run here. Problems that don't stop the
// Run come back as warnings; a non-nil error means refuse.
func Preflight(f Facts) (warnings []string, err error) {
	if f.Root && !f.Container {
		return nil, errors.New("run jboot as your normal user, not with sudo; it will ask for your password when it needs it")
	}
	if !f.HasApt {
		return nil, errors.New("only Debian and Ubuntu are supported (apt-get not found)")
	}
	if f.Arch != "amd64" && f.Arch != "arm64" {
		return nil, fmt.Errorf("unsupported CPU type %q", f.Arch)
	}
	if !f.Root && !f.HasSudo {
		return nil, errors.New("sudo is needed to install packages, and it isn't installed")
	}
	switch f.OSID {
	case "ubuntu":
		if versionLess(f.VersionID, 22, 4) {
			warnings = append(warnings, fmt.Sprintf("Ubuntu %s is older than the supported 22.04; continuing anyway", f.VersionID))
		}
	case "debian":
		if versionLess(f.VersionID, 12, 0) {
			warnings = append(warnings, fmt.Sprintf("Debian %s is older than the supported 12; continuing anyway", f.VersionID))
		}
	default:
		name := f.PrettyName
		if name == "" {
			name = f.OSID
		}
		warnings = append(warnings, fmt.Sprintf("%s is untested; continuing anyway", name))
	}
	return warnings, nil
}

// versionLess reports whether v ("22.04", "12") is below major.minor. An
// unparseable version is not considered less.
func versionLess(v string, major, minor int) bool {
	parts := strings.SplitN(v, ".", 3)
	ma, err := strconv.Atoi(parts[0])
	if err != nil {
		return false
	}
	mi := 0
	if len(parts) > 1 {
		mi, _ = strconv.Atoi(parts[1])
	}
	return ma < major || (ma == major && mi < minor)
}

func readOSRelease(path string) (map[string]string, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	out := map[string]string{}
	sc := bufio.NewScanner(file)
	for sc.Scan() {
		k, v, ok := strings.Cut(strings.TrimSpace(sc.Text()), "=")
		if !ok || strings.HasPrefix(k, "#") {
			continue
		}
		if uq, err := strconv.Unquote(v); err == nil {
			v = uq
		} else {
			v = strings.Trim(v, `'"`)
		}
		out[k] = v
	}
	return out, sc.Err()
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}
