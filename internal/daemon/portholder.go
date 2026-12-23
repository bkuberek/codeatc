package daemon

import (
	"context"
	"net"
	"os/exec"
	"strings"
	"time"
)

// portHolderTimeout bounds the lookup: it runs on a start that already failed, and must not hold it up.
const portHolderTimeout = 2 * time.Second

// portHolder names the process that listens on a loopback address, as "name (pid N)", for the log line of a
// receiver that cannot bind. It asks lsof, and answers "" when lsof is missing, finds nothing, or the address is
// not a host and a port: the log then names the address only.
func portHolder(ctx context.Context, addr string) string {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return ""
	}
	path, err := exec.LookPath("lsof")
	if err != nil {
		return ""
	}
	ctx, cancel := context.WithTimeout(ctx, portHolderTimeout)
	defer cancel()
	out, err := exec.CommandContext(ctx, path, "-nP", "-iTCP@"+net.JoinHostPort(host, port), "-sTCP:LISTEN", "-Fpc").Output()
	if err != nil {
		return ""
	}
	return parseLsofHolder(string(out))
}

// parseLsofHolder reads the first process of `lsof -Fpc` output: a "p<pid>" line, then its "c<command>" line.
func parseLsofHolder(out string) string {
	var pid, name string
	for _, line := range strings.Split(out, "\n") {
		switch {
		case strings.HasPrefix(line, "p") && pid == "":
			pid = line[1:]
		case strings.HasPrefix(line, "c") && pid != "" && name == "":
			name = line[1:]
		}
	}
	if pid == "" {
		return ""
	}
	if name == "" {
		return "pid " + pid
	}
	return name + " (pid " + pid + ")"
}
