package read

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

// A pipe with one place and nobody who answers.
func TestPipe(t *testing.T) {
	name := fmt.Sprintf(`\\.\pipe\dmc-test-%d`, os.Getpid())
	dial := func(patience time.Duration) error {
		ctx, cancel := context.WithTimeout(t.Context(), patience)
		defer cancel()
		c, err := openPipe(ctx, name)
		if err == nil {
			c.Close()
		}
		return err
	}
	if err := dial(time.Second); err == nil || !strings.Contains(err.Error(), "not running") {
		t.Fatalf("without a pipe: %v", err)
	}
	p, err := windows.UTF16PtrFromString(name)
	if err != nil {
		t.Fatal(err)
	}
	h, err := windows.CreateNamedPipe(p, windows.PIPE_ACCESS_DUPLEX, windows.PIPE_TYPE_BYTE, 1, 4096, 4096, 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(h)

	// A read that gets nothing is given up in time.
	c, err := openPipe(t.Context(), name)
	if err != nil {
		t.Fatal(err)
	}
	c.SetReadDeadline(time.Now().Add(50 * time.Millisecond))
	if _, err := c.Read(make([]byte, 1)); !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Errorf("a read without an answer: %v", err)
	}
	if err := dial(50 * time.Millisecond); !errors.Is(err, context.DeadlineExceeded) || !strings.Contains(err.Error(), "busy") {
		t.Errorf("a pipe without a free place: %v", err)
	}
	c.Close()
}
