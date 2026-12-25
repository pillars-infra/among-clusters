//go:build !windows

package edgenode

import (
	"context"
	"os"
	"os/exec"
	"strings"
)

// listening is empty where lsof is missing.
func listening(ctx context.Context) []Service {
	list, _ := exec.CommandContext(ctx, "lsof", "-nP", "-iTCP", "-sTCP:LISTEN", "-Fpcn").Output() // also fails when some processes are hidden
	return parseServices(list, os.Getpid(), func(pid string) string {
		path, _ := exec.CommandContext(ctx, "ps", "-o", "comm=", "-p", pid).Output()
		return strings.TrimSpace(string(path))
	})
}
