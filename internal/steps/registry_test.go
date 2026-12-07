package steps

import (
	"strings"
	"testing"

	"github.com/jnariai/jboot/internal/step"
)

func TestRegistryResolvesEveryStep(t *testing.T) {
	var all []string
	for _, s := range All(nil) {
		all = append(all, s.Info().ID)
	}
	sel, err := step.Resolve(All(nil), all)
	if err != nil {
		t.Fatalf("registry does not resolve (unknown Requires or cycle?): %v", err)
	}
	if len(sel.Steps) != len(All(nil)) {
		t.Errorf("selection has %d steps, registry %d", len(sel.Steps), len(All(nil)))
	}
	if first := sel.Steps[0].Info(); first.ID != "base" || !first.Hidden {
		t.Errorf("first step = %+v, want hidden base", first)
	}
}

func TestRegistryIDsAndOptionsUnique(t *testing.T) {
	ids := map[string]bool{}
	flags := map[string]bool{}
	for _, s := range All(nil) {
		info := s.Info()
		if ids[info.ID] {
			t.Errorf("duplicate step id %q", info.ID)
		}
		ids[info.ID] = true
		keys := map[string]bool{}
		for _, o := range info.Options {
			if keys[o.Key] {
				t.Errorf("%s: duplicate option %q", info.ID, o.Key)
			}
			keys[o.Key] = true
			if o.Flag != "" && flags[o.Flag] {
				t.Errorf("duplicate flag %q", o.Flag)
			}
			flags[o.Flag] = true
		}
	}
}

// A Group's Steps sit together, so the checklist shows each heading once.
func TestRegistryGroupsAreContiguous(t *testing.T) {
	seen := map[string]bool{}
	last := ""
	for _, s := range All(nil) {
		info := s.Info()
		if info.Hidden {
			continue
		}
		if info.Group == "" {
			t.Errorf("%s has no Group", info.ID)
		}
		if info.Group != last {
			if seen[info.Group] {
				t.Errorf("Group %q is split; %s is apart from the rest", info.Group, info.ID)
			}
			seen[info.Group], last = true, info.Group
		}
	}
}

// Rules the Managed config template (zshrc) must follow.
func TestManagedConfigRules(t *testing.T) {
	c := ManagedConfig
	idx := func(s string) int {
		i := strings.Index(c, s)
		if i < 0 {
			t.Fatalf("template missing %q", s)
		}
		return i
	}
	if idx("plugins/zsh-completions/src") > idx(`source "$ZSH/oh-my-zsh.sh"`) {
		t.Error("zsh-completions must be on fpath before oh-my-zsh.sh loads")
	}
	if !strings.Contains(c, "zsh-syntax-highlighting history-substring-search)") {
		t.Error("syntax-highlighting must come right before history-substring-search, last in plugins")
	}
	pluginsLine := c[idx("plugins=("):]
	pluginsLine = pluginsLine[:strings.IndexByte(pluginsLine, '\n')]
	if strings.Contains(pluginsLine, "zsh-completions") {
		t.Error("zsh-completions must not be in plugins=()")
	}
	lines := strings.Split(strings.TrimSpace(c), "\n")
	if !strings.Contains(lines[len(lines)-1], "source ~/.zshrc.local") {
		t.Error("~/.zshrc.local must be sourced last")
	}
	if !strings.Contains(c, `ZSH_THEME=""`) {
		t.Error("no Oh My Zsh theme; the Prompt comes from Starship")
	}
}
