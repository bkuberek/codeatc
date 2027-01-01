//go:build !darwin && !linux

package daemon

import "context"

const hasProcFS = false

func cpuModel(context.Context, *cpuDetail) string { return "" }

func coreKindsOf(context.Context) *coreKinds { return nil }
