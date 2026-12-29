package tmuxtest

import "context"

// NoScopes prevents terminal-handler tests from operating on real systemd units.
// Tests of scope ownership inject their own controller instead.
type NoScopes struct{}

func (NoScopes) Pane(int) string                    { return "" }
func (NoScopes) Alive(string) bool                  { return false }
func (NoScopes) Members(string) ([]int, error)      { return nil, nil }
func (NoScopes) Stop(context.Context, string) error { return nil }
