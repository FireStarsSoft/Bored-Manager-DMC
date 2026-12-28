package link

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"path/filepath"
)

// mostPath is below the 108 bytes that the systems have room for. Their own error only says "invalid argument".
const mostPath = 100

// SocketPath returns where the controller listens when nobody names another path.
func SocketPath() (string, error) {
	dir, err := socketDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "dmc", "control.sock"), nil
}

// place makes the path whole. On Linux a name that begins with @ would otherwise be a socket without a file, open to everybody.
func place(path string) (string, error) {
	path, err := filepath.Abs(path)
	if err == nil && len(path) > mostPath {
		err = fmt.Errorf("the path of the socket has %d bytes, and only %d are possible. Name a shorter one: %s", len(path), mostPath, path)
	}
	return path, err
}

func dialSocket(ctx context.Context, path string) (net.Conn, error) {
	return dialOr(ctx, path, "the controller does not run here, start dmc controller")
}

// dialOr says this when nobody listens there.
func dialOr(ctx context.Context, path, absent string) (net.Conn, error) {
	path, err := place(path)
	if err != nil {
		return nil, err
	}
	var d net.Dialer
	conn, err := d.DialContext(ctx, "unix", path)
	if err == nil {
		return conn, nil
	}
	// Windows does not say in its error that there is no file.
	if _, gone := os.Lstat(path); errors.Is(gone, fs.ErrNotExist) || errors.Is(err, refused) {
		return nil, fmt.Errorf("%s: %w", absent, err)
	}
	return nil, err
}

// Listen makes the socket of a controller or of a door, and its folder when it is not there. Only this user can open it. What one that was
// killed has left there is replaced; one that answers is not. Two controllers that start in the same moment are told apart by the lock of
// the store, which the controller has to take first. A door has no such lock: this keeps two apart only when they have the same path and the
// first one listens already.
func Listen(path string) (net.Listener, error) {
	path, err := place(path)
	if err != nil {
		return nil, err
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("cannot make the folder of the socket: %w", err)
	}
	f, err := os.Lstat(dir)
	if err != nil {
		return nil, err
	}
	if !f.IsDir() {
		return nil, fmt.Errorf("%s has to be a folder, not a link to one", dir)
	}
	if err := private(dir, f); err != nil {
		return nil, err
	}
	if err := clear(path); err != nil {
		return nil, err
	}
	l, err := net.Listen("unix", path)
	if err != nil {
		return nil, err
	}
	// Until here only the folder kept others out, which is enough.
	if err := os.Chmod(path, 0o600); err != nil {
		l.Close()
		return nil, err
	}
	return l, nil
}

// clear removes a socket on which nobody answers.
func clear(path string) error {
	f, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if f.Mode().Type() != fs.ModeSocket {
		return fmt.Errorf("%s is there and is no socket. Remove it, or name another path", path)
	}
	conn, err := net.Dial("unix", path)
	if err == nil {
		conn.Close()
		return fmt.Errorf("another dmc answers on %s", path)
	}
	if !errors.Is(err, refused) {
		return fmt.Errorf("cannot tell whether another dmc answers on %s: %w", path, err)
	}
	return os.Remove(path)
}
