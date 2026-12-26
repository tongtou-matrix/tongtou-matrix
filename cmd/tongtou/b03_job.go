package main

import (
	"errors"
	"fmt"
)

// The suspended child has exactly two possible outcomes. A failed step
// synchronously rolls back and cannot fall through to resume or re-launch.
func admitSuspended(assign, verify, resume, terminate func() error) error {
	for _, step := range []struct {
		name string
		run  func() error
	}{
		{"assign", assign},
		{"verify", verify},
		{"resume", resume},
	} {
		if err := step.run(); err != nil {
			cleanup := terminate()
			return errors.Join(fmt.Errorf("job %s: %w", step.name, err), cleanup)
		}
	}
	return nil
}
