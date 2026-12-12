//go:build darwin || dragonfly || freebsd || linux || netbsd || openbsd

package main

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

func TestTransactionLockUsesTheSharedCrossPortPath(t *testing.T) {
	root := t.TempDir()
	t.Setenv("XDG_STATE_HOME", root)
	path, err := transactionLockPath()
	if err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(root, "libtmux-mcp-dev", "swap", "state.lock")
	if path != want {
		t.Fatalf("transaction lock = %q, want %q", path, want)
	}
}

func TestTransactionLockInteroperatesWithPOSIXRecordLocks(t *testing.T) {
	lockPath := isolatedLockPath(t)
	lock, err := acquireTransactionLock()
	if err != nil {
		t.Fatal(err)
	}
	closed := false
	t.Cleanup(func() {
		if !closed {
			if err := lock.close(); err != nil {
				t.Error(err)
			}
		}
	})
	checkRecordLock(t, lockPath, "blocked")
	if err := lock.validate(); err != nil {
		t.Fatal(err)
	}
	checkRecordLock(t, lockPath, "blocked")
	if err := lock.close(); err != nil {
		t.Fatal(err)
	}
	closed = true
	checkRecordLock(t, lockPath, "available")
}

func TestReadingAConfigAliasRetainsTheDescriptorUntilUnlock(t *testing.T) {
	lockPath := isolatedLockPath(t)
	lock, err := acquireTransactionLock()
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := lock.close(); err != nil {
			t.Error(err)
		}
	}()
	alias := filepath.Join(t.TempDir(), "config.json")
	if err := os.Link(lockPath, alias); err != nil {
		t.Fatal(err)
	}
	if _, _, err := readBoundFile(alias); err == nil ||
		!strings.Contains(err.Error(), "active state lock") {
		t.Fatalf("alias read error = %v, want active-lock rejection", err)
	}
	if err := os.Remove(alias); err != nil {
		t.Fatal(err)
	}
	checkRecordLock(t, lockPath, "blocked")
}

func TestServerPreflightRunsBeforeTheTransactionLock(t *testing.T) {
	lockPath := isolatedLockPath(t)
	if err := os.WriteFile(lockPath, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	plan := preflightTestPlan()
	plan.configured["args"] = []any{recordLockTest, "--", "preflight", lockPath}
	target := jsonPreflightClient(t, "outside-lock", `{"mcpServers":{}}`)
	if err := usePreparedLocal([]client{target}, plan, false, true); err != nil {
		t.Fatal(err)
	}
}

const recordLockTest = "-test.run=^TestRecordLockClient$"

func checkRecordLock(t *testing.T, path, want string) {
	t.Helper()
	command := exec.CommandContext(t.Context(), os.Args[0], recordLockTest, "--", "probe", path)
	output, err := command.CombinedOutput()
	if err != nil {
		t.Fatalf("record-lock client: %v: %s", err, output)
	}
	if result, _, _ := strings.Cut(string(output), "\n"); result != want {
		t.Fatalf("record lock: got %q, want %q", output, want)
	}
}

// POSIX record locks belong to a process, so the contender has to run
// in another one, including when it doubles as the preflight server.
func TestRecordLockClient(t *testing.T) {
	args := flag.Args()
	if len(args) != 2 || (args[0] != "probe" && args[0] != "preflight") {
		return
	}
	mode, path := args[0], args[1]
	file, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	lock := syscall.Flock_t{Type: syscall.F_WRLCK}
	err = syscall.FcntlFlock(file.Fd(), syscall.F_SETLK, &lock)
	if closeErr := file.Close(); closeErr != nil {
		t.Fatal(closeErr)
	}
	if mode == "probe" && (errors.Is(err, syscall.EAGAIN) || errors.Is(err, syscall.EACCES)) {
		fmt.Println("blocked")
		return
	}
	if err != nil {
		t.Fatalf("record lock unavailable: %v", err)
	}
	if mode == "preflight" {
		if runPreflightHelper("success") != 0 {
			t.Fatal("preflight handshake failed")
		}
		return
	}
	fmt.Println("available")
}
