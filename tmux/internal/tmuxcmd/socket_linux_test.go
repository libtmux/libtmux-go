//go:build linux

package tmuxcmd

import (
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestPinSocketLinuxFDFallbackSurvivesReplacementAndCleansUp(t *testing.T) {
	path := filepath.Join(socketTestDirectory(t), "s")
	listener, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = listener.Close() }()

	source, err := os.Lstat(path)
	if err != nil {
		t.Fatal(err)
	}
	alias, release, err := pinSocketFallback(path, source)
	if err != nil {
		t.Fatalf("pinSocketFallback() error = %v", err)
	}
	if !strings.HasPrefix(alias, "/proc/") {
		t.Fatalf("alias = %q, want /proc/<pid>/fd/<fd>", alias)
	}

	if err := os.Rename(path, path+".retired"); err != nil {
		t.Fatal(err)
	}
	replacement, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = replacement.Close() }()

	accepted := make(chan error, 1)
	go func() {
		conn, acceptErr := listener.Accept()
		if acceptErr == nil {
			defer func() { _ = conn.Close() }()
			_ = conn.SetDeadline(time.Now().Add(2 * time.Second))
			_, acceptErr = io.WriteString(conn, "fd-pinned")
		}
		accepted <- acceptErr
	}()

	conn, err := net.DialTimeout("unix", alias, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	_ = conn.SetDeadline(time.Now().Add(2 * time.Second))

	if err := release(); err != nil {
		t.Fatalf("release() error = %v", err)
	}
	data, err := io.ReadAll(conn)
	if err != nil || string(data) != "fd-pinned" {
		t.Fatalf("pinned fd route = (%q, %v), want fd-pinned", data, err)
	}
	if err := <-accepted; err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(alias); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("released fd path %q still exists: %v", alias, err)
	}
}

func TestIsSocketPinUnsupportedClassifiesPlatformErrors(t *testing.T) {
	t.Parallel()

	for _, err := range []error{
		syscall.EPERM,
		syscall.EACCES,
		syscall.EXDEV,
		syscall.EROFS,
		syscall.ENOTSUP,
		errSocketPathTooLong,
		ErrSocketPinUnsupported,
	} {
		if !isSocketPinUnsupported(err) {
			t.Errorf("isSocketPinUnsupported(%v) = false, want true", err)
		}
	}
	if isSocketPinUnsupported(os.ErrNotExist) {
		t.Error("isSocketPinUnsupported(os.ErrNotExist) = true, want false")
	}
}
