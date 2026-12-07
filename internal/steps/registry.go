// Package steps holds jboot's Steps and the registry that lists them.
// Each Step lives in its own file.
package steps

import (
	"github.com/jnariai/jboot/internal/step"
	"github.com/jnariai/jboot/internal/system"
)

// Checklist groups, in display order.
const (
	groupShell  = "Shell"
	groupGit    = "Git & GitHub"
	groupDocker = "Docker"
)

// All returns every Step in display order, a Group's Steps together. The order is also the
// tie-break when ordering a Selection.
//
// sys is what the Steps run against. It may be nil when only Info is needed
// (e.g. `jboot list`): Info never touches sys.
func All(sys *system.System) []step.Step {
	return []step.Step{
		Base{sys},
		Zsh{sys: sys},
		Git{sys: sys},
		SSH{sys},
		lazygit(sys),
		Docker{sys: sys},
		lazydocker(sys),
		lazysail(sys),
	}
}
