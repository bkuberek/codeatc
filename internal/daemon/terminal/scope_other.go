//go:build !linux

package terminal

import "context"

type systemScopes struct{}

func (systemScopes) Pane(int) string                    { return "" }
func (systemScopes) Alive(string) bool                  { return false }
func (systemScopes) Members(string) ([]int, error)      { return nil, nil }
func (systemScopes) Stop(context.Context, string) error { return nil }
