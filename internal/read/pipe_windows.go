package read

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"time"

	"golang.org/x/sys/windows"
)

// pipe is where Docker Desktop listens on Windows. It is gone when Docker Desktop is off, so asking cannot start it.
const pipe = `\\.\pipe\docker_engine`

func dialPipe(ctx context.Context) (net.Conn, error) { return openPipe(ctx, pipe) }

func openPipe(ctx context.Context, name string) (net.Conn, error) {
	for {
		// Overlapped: only so can a read be given up, and be there at the same time as a write.
		f, err := os.OpenFile(name, os.O_RDWR|windows.O_FILE_FLAG_OVERLAPPED, 0)
		switch {
		case err == nil:
			return conn{f}, nil
		case errors.Is(err, fs.ErrNotExist):
			return nil, errors.New("Docker Desktop is not running")
		case !errors.Is(err, windows.ERROR_PIPE_BUSY):
			return nil, err
		}
		select {
		case <-ctx.Done():
			return nil, fmt.Errorf("%s is busy: %w", name, ctx.Err())
		case <-time.After(10 * time.Millisecond):
		}
	}
}

// conn makes a connection of an open pipe. A file has all of it but the addresses, which nobody needs.
type conn struct{ *os.File }

func (conn) LocalAddr() net.Addr  { return addr{} }
func (conn) RemoteAddr() net.Addr { return addr{} }

type addr struct{}

func (addr) Network() string { return "pipe" }
func (addr) String() string  { return "pipe" }
