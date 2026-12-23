package proc

// System returns the Source for this machine: /proc on Linux.
func System() Source { return Procfs{Root: "/proc"} }
