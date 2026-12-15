package tmux

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/libtmux/libtmux-go/tmux/internal/hangguard"
)

func TestControlLanePoolSignalsEveryClientBeforeWaiting(t *testing.T) {
	tests := []struct {
		name  string
		close func(*controlLanePool) error
	}{
		{name: "Close", close: (*controlLanePool).close},
		{name: "CloseContext", close: func(pool *controlLanePool) error {
			return pool.closeContext(context.Background())
		}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			firstEntered := make(chan struct{})
			releaseFirst := make(chan struct{})
			first := newControlPoolCloseTestClient(controlPoolCloseWriter{
				entered: firstEntered,
				release: releaseFirst,
			})
			second := newControlPoolCloseTestClient(controlPoolCloseWriter{})
			pool := newControlLanePool([]*ControlClient{first, second})
			closed := make(chan error, 1)
			go func() { closed <- test.close(pool) }()

			released := false
			release := func() {
				if !released {
					close(releaseFirst)
					released = true
				}
			}
			defer release()
			select {
			case <-firstEntered:
			case <-time.After(hangguard.Wait):
				t.Fatal("first client did not begin resource close")
			}
			select {
			case <-second.stopRequests:
			case <-time.After(hangguard.Wait):
				t.Fatal("second client was not signaled while the first waited")
			}
			release()
			if err := <-closed; err != nil {
				t.Fatalf("close error = %v", err)
			}
		})
	}
}

type controlPoolCloseWriter struct {
	entered chan struct{}
	release <-chan struct{}
}

func (w controlPoolCloseWriter) Write(data []byte) (int, error) { return len(data), nil }

func (w controlPoolCloseWriter) Close() error {
	if w.entered != nil {
		close(w.entered)
	}
	if w.release != nil {
		<-w.release
	}
	return nil
}

func newControlPoolCloseTestClient(stdin io.WriteCloser) *ControlClient {
	requestDone := make(chan struct{})
	close(requestDone)
	done := make(chan struct{})
	close(done)
	return &ControlClient{
		stdin:         stdin,
		stdout:        io.NopCloser(strings.NewReader("")),
		notifications: newControlNotificationQueue(128),
		stopRequests:  make(chan struct{}),
		requestDone:   requestDone,
		closing:       make(chan struct{}),
		done:          done,
		closeDone:     make(chan struct{}),
	}
}

func TestControlLanePoolDrainedErrorNeverInheritsErrOutcomeUnknown(t *testing.T) {
	t.Parallel()

	client := newControlPoolCloseTestClient(controlPoolCloseWriter{})
	pool := newControlLanePool([]*ControlClient{client})

	acquired, err := pool.acquire(context.Background())
	if err != nil {
		t.Fatalf("acquire() error = %v", err)
	}
	streamLoss := fmt.Errorf("%w: broken control pipe", ErrControlStreamLost)
	pool.release(acquired, outcomeUnknown(streamLoss))

	_, err = pool.acquire(context.Background())
	if err == nil {
		t.Fatal("acquire() after drained pool returned nil error, want closure error")
	}
	if errors.Is(err, ErrOutcomeUnknown) {
		t.Fatalf("unsent acquire() after drained pool inherited ErrOutcomeUnknown: %v", err)
	}
	if !errors.Is(err, ErrControlClosed) {
		t.Fatalf("unsent acquire() error = %v, want ErrControlClosed", err)
	}
	if !errors.Is(err, ErrControlStreamLost) {
		t.Fatalf("unsent acquire() error = %v, want underlying ErrControlStreamLost", err)
	}

	bareClient := newControlPoolCloseTestClient(controlPoolCloseWriter{})
	barePool := newControlLanePool([]*ControlClient{bareClient})
	acquired, err = barePool.acquire(context.Background())
	if err != nil {
		t.Fatalf("acquire() error = %v", err)
	}
	barePool.release(acquired, ErrOutcomeUnknown)

	_, err = barePool.acquire(context.Background())
	if !errors.Is(err, ErrControlClosed) || errors.Is(err, ErrOutcomeUnknown) {
		t.Fatalf("unsent acquire() after bare ErrOutcomeUnknown = %v, want ErrControlClosed without ErrOutcomeUnknown", err)
	}
}
