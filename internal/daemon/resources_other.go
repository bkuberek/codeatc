//go:build !darwin && !linux

package daemon

import (
	"context"
	"errors"
)

var errUnsupportedOS = errors.New("atcd measures macOS and Linux machines only")

func readLoad(context.Context) (l1, l5, l15 float64, err error) { return 0, 0, 0, errUnsupportedOS }

func readMemory(context.Context) (memoryReading, error) { return memoryReading{}, errUnsupportedOS }

func osVersion(context.Context) string { return "" }

func readCPU(context.Context, *cpuState) (*float64, error) { return nil, errUnsupportedOS }

func readPressures(context.Context) (cpu, io *pressureSome) { return nil, nil }

func readUptime(context.Context) (*int64, error) { return nil, errUnsupportedOS }
