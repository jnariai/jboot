package run

import (
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/jnariai/jboot/internal/step"
	"github.com/jnariai/jboot/internal/steps"
)

// testInfos mirrors the real Step Options: bool flags that negate a "true"
// Default, a bool flag with a "false" Default, and string flags.
func testInfos() []step.Info {
	return []step.Info{
		{ID: "base", Hidden: true},
		{ID: "zsh", Options: []step.Option{
			{Key: "nerd-font", Kind: step.KindBool, Default: "true", Flag: "--zsh-no-nerd-font"},
			{Key: "chsh", Kind: step.KindBool, Default: "true", Flag: "--zsh-no-chsh"},
		}},
		{ID: "ssh", Options: []step.Option{
			{Key: "email", Kind: step.KindString, Flag: "--ssh-email"},
			{Key: "name", Kind: step.KindString, Default: "someone", Flag: "--ssh-name"},
		}},
		{ID: "docker", Options: []step.Option{
			{Key: "verbose", Kind: step.KindBool, Default: "false", Flag: "--docker-verbose"},
			{Key: "noflag", Kind: step.KindBool, Default: "true"},
		}},
		{ID: "lazygit"},
	}
}

type opts = map[string]map[string]string

func TestParse(t *testing.T) {
	tests := []struct {
		name string
		args []string
		want Args
	}{
		{"nothing", nil, Args{}},
		{"version", []string{"version"}, Args{Command: "version"}},
		{"list", []string{"list"}, Args{Command: "list"}},
		{"help short", []string{"-h"}, Args{Help: true}},
		{"help long after command", []string{"install", "--help"}, Args{Command: "install", Help: true}},
		{"install steps", []string{"install", "zsh", "lazygit"}, Args{Command: "install", Steps: []string{"zsh", "lazygit"}}},
		{"hidden step may be named", []string{"install", "base"}, Args{Command: "install", Steps: []string{"base"}}},
		{"global flags anywhere", []string{"--dry-run", "install", "zsh", "-y", "--no-color"},
			Args{Command: "install", Steps: []string{"zsh"}, DryRun: true, Yes: true, NoColor: true}},
		{"yes long", []string{"--yes"}, Args{Yes: true}},
		{"all without command", []string{"--all", "--yes"}, Args{All: true, Yes: true}},
		{"bool flag negates true default", []string{"install", "zsh", "--zsh-no-chsh"},
			Args{Command: "install", Steps: []string{"zsh"}, Options: opts{"zsh": {"chsh": "false"}}}},
		{"bool flag negates false default", []string{"--docker-verbose"},
			Args{Options: opts{"docker": {"verbose": "true"}}}},
		{"two bool flags", []string{"--zsh-no-chsh", "--zsh-no-nerd-font"},
			Args{Options: opts{"zsh": {"chsh": "false", "nerd-font": "false"}}}},
		{"string flag separate value", []string{"install", "ssh", "--ssh-email", "me@example.com", "lazygit"},
			Args{Command: "install", Steps: []string{"ssh", "lazygit"}, Options: opts{"ssh": {"email": "me@example.com"}}}},
		{"string flag with equals", []string{"--ssh-email=me@example.com", "--ssh-name=Jo Doe"},
			Args{Options: opts{"ssh": {"email": "me@example.com", "name": "Jo Doe"}}}},
		{"string flag with equals in value", []string{"--ssh-name=a=b"}, Args{Options: opts{"ssh": {"name": "a=b"}}}},
		{"string flag explicitly empty", []string{"--ssh-email="}, Args{Options: opts{"ssh": {"email": ""}}}},
		{"last string flag wins", []string{"--ssh-name", "a", "--ssh-name", "b"}, Args{Options: opts{"ssh": {"name": "b"}}}},
		{"option for a step not named", []string{"install", "lazygit", "--zsh-no-chsh"},
			Args{Command: "install", Steps: []string{"lazygit"}, Options: opts{"zsh": {"chsh": "false"}}}},
		{"double dash ends flags", []string{"install", "--", "zsh"}, Args{Command: "install", Steps: []string{"zsh"}}},
		{"summary json separate path", []string{"install", "zsh", "--summary-json", "/tmp/s.json"},
			Args{Command: "install", Steps: []string{"zsh"}, SummaryJSON: "/tmp/s.json"}},
		{"summary json with equals", []string{"--summary-json=out.json", "--yes"}, Args{Yes: true, SummaryJSON: "out.json"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := Parse(tt.args, testInfos())
			if err != nil {
				t.Fatalf("Parse(%q): %v", tt.args, err)
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("Parse(%q)\n got  %+v\n want %+v", tt.args, got, tt.want)
			}
		})
	}
}

func TestParseUsageErrors(t *testing.T) {
	tests := []struct {
		args    []string
		wantMsg string
	}{
		{[]string{"--bogus"}, "unknown option: --bogus"},
		{[]string{"-x"}, "unknown option: -x"},
		{[]string{"frobnicate"}, "unknown command: frobnicate"},
		{[]string{"zsh"}, "unknown command: zsh"},
		{[]string{"install", "nope"}, `unknown step "nope"`},
		{[]string{"version", "zsh"}, "version takes no arguments"},
		{[]string{"list", "zsh"}, "list takes no arguments"},
		{[]string{"--", "zsh"}, "unknown command: zsh"},
		{[]string{"--ssh-email"}, "--ssh-email needs a value"},
		{[]string{"--ssh-email", "--yes"}, "--ssh-email needs a value"},
		{[]string{"--zsh-no-chsh=false"}, "--zsh-no-chsh takes no value"},
		{[]string{"--yes=true"}, "--yes takes no value"},
		{[]string{"--all=1"}, "--all takes no value"},
		{[]string{"--summary-json"}, "--summary-json needs a path"},
		{[]string{"--summary-json", "--yes"}, "--summary-json needs a path"},
		{[]string{"--summary-json="}, "--summary-json needs a path"},
	}
	for _, tt := range tests {
		t.Run(strings.Join(tt.args, " "), func(t *testing.T) {
			_, err := Parse(tt.args, testInfos())
			var u UsageError
			if !errors.As(err, &u) {
				t.Fatalf("err = %v, want UsageError", err)
			}
			if !strings.Contains(u.Msg, tt.wantMsg) {
				t.Errorf("msg = %q, want it to contain %q", u.Msg, tt.wantMsg)
			}
		})
	}
}

func TestOptionValues(t *testing.T) {
	infos := testInfos()
	tests := []struct {
		name  string
		infos []step.Info
		flags opts
		want  opts
	}{
		{"defaults only", infos, nil, opts{
			"zsh":    {"nerd-font": "true", "chsh": "true"},
			"ssh":    {"email": "", "name": "someone"},
			"docker": {"verbose": "false", "noflag": "true"},
		}},
		{"flags override defaults", infos, opts{"zsh": {"chsh": "false"}, "ssh": {"email": "a@b.c"}}, opts{
			"zsh":    {"nerd-font": "true", "chsh": "false"},
			"ssh":    {"email": "a@b.c", "name": "someone"},
			"docker": {"verbose": "false", "noflag": "true"},
		}},
		{"empty flag value overrides a default", infos[2:3], opts{"ssh": {"name": ""}}, opts{
			"ssh": {"email": "", "name": ""},
		}},
		{"flags for Steps outside the Selection are dropped", infos[4:], opts{"zsh": {"chsh": "false"}}, opts{}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := OptionValues(tt.infos, tt.flags); !reflect.DeepEqual(got, tt.want) {
				t.Errorf("got %v, want %v", got, tt.want)
			}
		})
	}
}

// The real registry: every Option flag parses and lands on its Step and Key,
// and no Option flag shadows a global flag.
func TestRealOptionFlags(t *testing.T) {
	var infos []step.Info
	for _, s := range steps.All(nil) {
		infos = append(infos, s.Info())
	}
	globals := []string{"-h", "--help", "-y", "--yes", "--all", "--dry-run", "--no-color", summaryJSONFlag}
	for _, info := range infos {
		for _, o := range info.Options {
			if o.Flag == "" {
				continue
			}
			for _, g := range globals {
				if o.Flag == g {
					t.Errorf("%s.%s: flag %s shadows a global flag", info.ID, o.Key, o.Flag)
				}
			}
			args := []string{o.Flag}
			want := opposite(o.Default)
			if o.Kind == step.KindString {
				args, want = append(args, "value"), "value"
			}
			a, err := Parse(args, infos)
			if err != nil {
				t.Errorf("%s: %v", o.Flag, err)
				continue
			}
			if got := a.Options[info.ID][o.Key]; got != want {
				t.Errorf("%s: %s.%s = %q, want %q", o.Flag, info.ID, o.Key, got, want)
			}
		}
	}
}

func TestSpecFlagMapping(t *testing.T) {
	var infos []step.Info
	for _, s := range steps.All(nil) {
		infos = append(infos, s.Info())
	}
	a, err := Parse([]string{"--zsh-no-nerd-font", "--zsh-no-chsh", "--ssh-email", "ci@example.com", "--ssh-name=CI"}, infos)
	if err != nil {
		t.Fatal(err)
	}
	want := opts{"zsh": {"nerd-font": "false", "chsh": "false"}, "ssh": {"email": "ci@example.com", "name": "CI"}}
	if !reflect.DeepEqual(a.Options, want) {
		t.Errorf("got %v, want %v", a.Options, want)
	}
}

func TestOptionUsage(t *testing.T) {
	got := strings.Join(OptionUsage(testInfos()), "\n")
	for _, want := range []string{"--zsh-no-chsh", "zsh.chsh = false", "--ssh-email <value>", "ssh.email", "docker.verbose = true"} {
		if !strings.Contains(got, want) {
			t.Errorf("usage missing %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "noflag") {
		t.Errorf("an Option without a flag is listed:\n%s", got)
	}
}
