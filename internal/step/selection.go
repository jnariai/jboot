package step

import (
	"fmt"
	"strings"
)

// Selection is the ordered set of Steps chosen for a Run, after Requires and
// hidden Steps have been added. Every Step comes after the Steps it Requires.
type Selection struct {
	Steps []Step
	// Added lists the visible Steps that were not chosen but were pulled in
	// through Requires, so the interface can say so.
	Added []Info
}

// UnknownStepError is returned when a chosen or required ID is not in the
// registry.
type UnknownStepError struct{ ID string }

func (e UnknownStepError) Error() string { return fmt.Sprintf("unknown step %q", e.ID) }

// Resolve builds the Selection for the chosen Step IDs from the registry.
// Hidden Steps are always included. Ordering: a Step after everything it
// Requires; otherwise registry order.
func Resolve(registry []Step, chosen []string) (Selection, error) {
	byID := make(map[string]Step, len(registry))
	for _, s := range registry {
		byID[s.Info().ID] = s
	}

	wanted := map[string]bool{}
	for _, id := range chosen {
		if _, ok := byID[id]; !ok {
			return Selection{}, UnknownStepError{id}
		}
		wanted[id] = true
	}

	const (
		unvisited = iota
		visiting
		visited
	)
	state := map[string]int{}
	var sel Selection
	var path []string

	var visit func(id string) error
	visit = func(id string) error {
		s, ok := byID[id]
		if !ok {
			return UnknownStepError{id}
		}
		switch state[id] {
		case visited:
			return nil
		case visiting:
			return fmt.Errorf("requires cycle: %s -> %s", strings.Join(path, " -> "), id)
		}
		state[id] = visiting
		path = append(path, id)
		for _, dep := range s.Info().Requires {
			if err := visit(dep); err != nil {
				return err
			}
		}
		path = path[:len(path)-1]
		state[id] = visited
		sel.Steps = append(sel.Steps, s)
		if info := s.Info(); !wanted[id] && !info.Hidden {
			sel.Added = append(sel.Added, info)
		}
		return nil
	}

	for _, s := range registry {
		info := s.Info()
		if info.Hidden || wanted[info.ID] {
			if err := visit(info.ID); err != nil {
				return Selection{}, err
			}
		}
	}
	return sel, nil
}
