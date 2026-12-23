package localsock_test

import "syscall"

// detached starts a process in a session of its own, so that it has no controlling terminal whatever this
// test run's own standard input is.
func detached() *syscall.SysProcAttr { return &syscall.SysProcAttr{Setsid: true} }
