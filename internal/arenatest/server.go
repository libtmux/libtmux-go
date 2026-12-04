// Package arenatest verifies the endpoint lent to documentation tests.
package arenatest

import (
	"context"
	"fmt"
	"strconv"

	"github.com/libtmux/libtmux-go/tmux"
)

// Identity reads the PID and socket from the daemon itself.
func Identity(ctx context.Context, server tmux.Server) (int, string, error) {
	pidValue, err := displayMessage(ctx, server, "#{pid}")
	if err != nil {
		return 0, "", fmt.Errorf("read arena server pid: %w", err)
	}
	pid, err := strconv.Atoi(pidValue)
	if err != nil {
		return 0, "", fmt.Errorf("parse arena server pid %q: %w", pidValue, err)
	}
	if pid <= 0 {
		return 0, "", fmt.Errorf("invalid arena server pid %d", pid)
	}
	socket, err := displayMessage(ctx, server, "#{socket_path}")
	if err != nil {
		return 0, "", fmt.Errorf("read arena server socket path: %w", err)
	}
	if socket != server.SocketPath() {
		return 0, "", fmt.Errorf("arena socket path %q does not match requested %q", socket, server.SocketPath())
	}
	return pid, socket, nil
}

func displayMessage(ctx context.Context, server tmux.Server, format string) (string, error) {
	result, err := server.Cmd(ctx, "display-message", "-p", format)
	if err != nil {
		return "", err
	}
	if result.ExitCode != 0 || len(result.Stdout) != 1 {
		return "", fmt.Errorf("exit %d, stdout %q", result.ExitCode, result.Stdout)
	}
	return result.Stdout[0], nil
}
