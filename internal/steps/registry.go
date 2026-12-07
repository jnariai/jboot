// Package steps holds jboot's Steps and the registry that lists them.
// Each Step lives in its own file.
package steps

import (
	"github.com/jnariai/jboot/internal/step"
	"github.com/jnariai/jboot/internal/system"
)

// All returns every Step in display order. The order is also the
// tie-break when ordering a Selection.
//
// sys is what the Steps run against. It may be nil when only Info is needed
// (e.g. `jboot list`): Info never touches sys.
func All(sys *system.System) []step.Step {
	return []step.Step{
		Base{sys},
		Git{sys: sys},
		Zsh{sys: sys},
		SSH{sys},
		Docker{sys: sys},
		lazydocker(sys),
		lazygit(sys),
	}
}
