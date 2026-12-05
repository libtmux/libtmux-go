package tmux_test

import (
	"context"
	"fmt"
	"os"
	"time"

	"github.com/libtmux/libtmux-go/internal/arenatest"
)

func arenaTestMain(run func() int) (code int) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	loan, err := arenatest.Open(ctx, "go-tmux-examples", os.LookupEnv)
	cancel()
	if err != nil {
		fmt.Fprintln(os.Stderr, "arena:", err)
		return 2
	}
	if loan.Active() {
		exampleLoan.server = &loan.Server
	}
	defer func() {
		if err := loan.Close(); err != nil {
			fmt.Fprintln(os.Stderr, "arena: release socket:", err)
			code = 1
		}
	}()
	code = run()
	if code != 0 || !loan.Active() {
		return code
	}
	if !exampleLoan.used {
		fmt.Fprintln(os.Stderr, "arena: no documented example used the lent server")
		return 1
	}
	ctx, cancel = context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := loan.Emit(ctx, os.Stdout, "tmux/example_test.go"); err != nil {
		fmt.Fprintln(os.Stderr, "arena: emit evidence:", err)
		return 1
	}
	return 0
}
