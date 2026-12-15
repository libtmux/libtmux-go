//go:build linux

package tmuxcmd

import (
	"errors"
	"fmt"
	"os"
	"runtime"
	"sync"
	"syscall"
)

func pinSocketFallback(path string, source os.FileInfo) (string, func() error, error) {
	fd, err := syscall.Open(path, syscall.O_PATH|syscall.O_NOFOLLOW|syscall.O_CLOEXEC, 0)
	if err != nil {
		return "", nil, fmt.Errorf("open control socket handle: %w", err)
	}
	file := os.NewFile(uintptr(fd), path)
	alias := fmt.Sprintf("/proc/%d/fd/%d", os.Getpid(), fd)
	pinned, err := os.Stat(alias)
	if err != nil {
		return "", nil, errors.Join(fmt.Errorf("stat pinned socket handle: %w", err), file.Close())
	}
	if pinned.Mode()&os.ModeSocket == 0 || !os.SameFile(source, pinned) {
		return "", nil, errors.Join(errControlSocketChanged, file.Close())
	}
	release := sync.OnceValue(func() error {
		err := file.Close()
		runtime.KeepAlive(file)
		return err
	})
	return alias, release, nil
}
