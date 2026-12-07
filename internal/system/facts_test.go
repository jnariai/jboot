package system

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestReadOSRelease(t *testing.T) {
	tests := []struct {
		name    string
		content string
		want    map[string]string
	}{
		{
			name:    "quoted and unquoted values",
			content: "ID=ubuntu\nVERSION_ID=\"24.04\"\nPRETTY_NAME=\"Ubuntu 24.04.1 LTS\"\nNAME='Ubuntu'\n",
			want:    map[string]string{"ID": "ubuntu", "VERSION_ID": "24.04", "PRETTY_NAME": "Ubuntu 24.04.1 LTS", "NAME": "Ubuntu"},
		},
		{
			name:    "comments and blank lines are ignored",
			content: "# a comment\n\n  ID=debian  \n#ID=ubuntu\nnot a pair\n",
			want:    map[string]string{"ID": "debian"},
		},
		{
			name:    "escaped quotes",
			content: `PRETTY_NAME="say \"hi\""` + "\n",
			want:    map[string]string{"PRETTY_NAME": `say "hi"`},
		},
		{
			name:    "empty value",
			content: "VERSION_CODENAME=\n",
			want:    map[string]string{"VERSION_CODENAME": ""},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "os-release")
			if err := os.WriteFile(path, []byte(tt.content), 0o644); err != nil {
				t.Fatal(err)
			}
			got, err := readOSRelease(path)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("got %v, want %v", got, tt.want)
			}
		})
	}
}

func TestReadOSReleaseMissing(t *testing.T) {
	if _, err := readOSRelease(filepath.Join(t.TempDir(), "nope")); !os.IsNotExist(err) {
		t.Errorf("err = %v, want not-exist", err)
	}
}

func TestOSFactsCodename(t *testing.T) {
	tests := []struct {
		name string
		osr  map[string]string
		want string
	}{
		{"ubuntu", map[string]string{"ID": "ubuntu", "VERSION_CODENAME": "noble", "UBUNTU_CODENAME": "noble"}, "noble"},
		{"debian", map[string]string{"ID": "debian", "VERSION_CODENAME": "bookworm"}, "bookworm"},
		{"derivative uses UBUNTU_CODENAME", map[string]string{"ID": "linuxmint", "VERSION_CODENAME": "wilma", "UBUNTU_CODENAME": "noble"}, "noble"},
		{"none", map[string]string{"ID": "ubuntu"}, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var f Facts
			f.setOSRelease(tt.osr)
			if f.Codename != tt.want {
				t.Errorf("Codename = %q, want %q", f.Codename, tt.want)
			}
			if f.OSID != tt.osr["ID"] {
				t.Errorf("OSID = %q, want %q", f.OSID, tt.osr["ID"])
			}
		})
	}
}

func TestPreflight(t *testing.T) {
	ok := Facts{OSID: "ubuntu", VersionID: "24.04", PrettyName: "Ubuntu 24.04 LTS", HasApt: true, HasSudo: true, Arch: "amd64"}
	with := func(change func(*Facts)) Facts {
		f := ok
		change(&f)
		return f
	}
	tests := []struct {
		name     string
		facts    Facts
		wantErr  string // substring; "" means allowed
		wantWarn string // substring of the only warning; "" means none
	}{
		{name: "supported ubuntu", facts: ok},
		{name: "supported debian", facts: with(func(f *Facts) { f.OSID, f.VersionID = "debian", "12" })},
		{name: "ubuntu 22.04 is supported", facts: with(func(f *Facts) { f.VersionID = "22.04" })},
		{name: "root outside a container is refused", facts: with(func(f *Facts) { f.Root = true }), wantErr: "normal user"},
		{name: "root inside a container is allowed", facts: with(func(f *Facts) { f.Root, f.Container = true, true })},
		{name: "root in a container needs no sudo", facts: with(func(f *Facts) { f.Root, f.Container, f.HasSudo = true, true, false })},
		{name: "no apt is refused", facts: with(func(f *Facts) { f.HasApt = false }), wantErr: "Debian"},
		{name: "no sudo is refused", facts: with(func(f *Facts) { f.HasSudo = false }), wantErr: "sudo"},
		{name: "arm64 is allowed", facts: with(func(f *Facts) { f.Arch = "arm64" })},
		{name: "other CPU is refused", facts: with(func(f *Facts) { f.Arch = "386" }), wantErr: "CPU"},
		{name: "old ubuntu warns", facts: with(func(f *Facts) { f.VersionID = "20.04" }), wantWarn: "Ubuntu 20.04"},
		{name: "old debian warns", facts: with(func(f *Facts) { f.OSID, f.VersionID = "debian", "11" }), wantWarn: "Debian 11"},
		{name: "unknown distro warns", facts: with(func(f *Facts) { f.OSID, f.PrettyName = "linuxmint", "Linux Mint 22" }), wantWarn: "Linux Mint 22 is untested"},
		{name: "unknown distro without a pretty name", facts: with(func(f *Facts) { f.OSID, f.PrettyName = "pop", "" }), wantWarn: "pop is untested"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			warnings, err := Preflight(tt.facts)
			switch {
			case tt.wantErr == "" && err != nil:
				t.Fatalf("refused: %v", err)
			case tt.wantErr != "" && err == nil:
				t.Fatalf("allowed, want refusal containing %q", tt.wantErr)
			case tt.wantErr != "" && !strings.Contains(err.Error(), tt.wantErr):
				t.Fatalf("err = %q, want it to contain %q", err, tt.wantErr)
			}
			if tt.wantWarn == "" {
				if len(warnings) != 0 {
					t.Errorf("warnings = %q, want none", warnings)
				}
				return
			}
			if len(warnings) != 1 || !strings.Contains(warnings[0], tt.wantWarn) {
				t.Errorf("warnings = %q, want one containing %q", warnings, tt.wantWarn)
			}
		})
	}
}

func TestVersionLess(t *testing.T) {
	tests := []struct {
		v            string
		major, minor int
		want         bool
	}{
		{"20.04", 22, 4, true},
		{"22.04", 22, 4, false},
		{"22.10", 22, 4, false},
		{"24.04", 22, 4, false},
		{"22", 22, 4, true},
		{"11", 12, 0, true},
		{"12", 12, 0, false},
		{"13", 12, 0, false},
		{"12.5", 12, 0, false},
		{"", 12, 0, false},
		{"trixie/sid", 12, 0, false},
	}
	for _, tt := range tests {
		if got := versionLess(tt.v, tt.major, tt.minor); got != tt.want {
			t.Errorf("versionLess(%q, %d, %d) = %v, want %v", tt.v, tt.major, tt.minor, got, tt.want)
		}
	}
}
