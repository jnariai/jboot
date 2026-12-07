package steps

import (
	"context"
	"strings"

	"github.com/jnariai/jboot/internal/step"
	"github.com/jnariai/jboot/internal/system"
)

var basePackages = []string{"git", "curl", "ca-certificates"}

// Base is the Base Step: packages every other Step assumes.
type Base struct{ sys *system.System }

func (Base) Info() step.Info {
	return step.Info{ID: "base", Title: "Base packages", Hidden: true, Description: strings.Join(basePackages, ", ")}
}

func (b Base) Run(ctx context.Context, env step.Env) step.Report {
	t := newTracker(env)
	t.stage("checking " + strings.Join(basePackages, ", "))
	missing := b.sys.MissingPackages(ctx, basePackages...)
	if len(missing) == 0 {
		return t.done(nil)
	}
	err := t.do("install "+strings.Join(missing, " "), func() error {
		return b.sys.AptInstall(ctx, missing...)
	})
	return t.done(err)
}
