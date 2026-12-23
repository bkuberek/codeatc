//go:build !darwin && !linux

package proc

import (
	"context"
	"errors"
	"time"
)

// unsupported is the Source of an operating system the specs do not cover.
type unsupported struct{}

// System returns a Source that fails every read: atcd runs on macOS and Linux only.
func System() Source { return unsupported{} }

var errUnsupported = errors.New("session discovery supports macOS and Linux only")

func (unsupported) Table(context.Context) (*Table, error)        { return nil, errUnsupported }
func (unsupported) Flags(context.Context, int) ([]string, error) { return nil, errUnsupported }
func (unsupported) Cwd(context.Context, int) (string, error)     { return "", errUnsupported }
func (unsupported) Exe(context.Context, int) (string, error)     { return "", errUnsupported }
func (unsupported) OpenFiles(context.Context, []int, string) (map[string][]int, error) {
	return nil, errUnsupported
}
func (unsupported) CPU(context.Context, []int) (map[int]time.Duration, error) {
	return nil, errUnsupported
}
