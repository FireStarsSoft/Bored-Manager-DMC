package hold

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
	"time"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/view"
)

// Greeted waits until dmc-agent job has greeted over a connection, and gives back one on which that can be read again. Before the greeting nothing
// is asked for, so who gets an error can take another way, and the command still runs once. After an error conn is closed.
func Greeted(ctx context.Context, conn io.ReadWriteCloser, within time.Duration) (io.ReadWriteCloser, error) {
	soon, stop := context.WithTimeout(ctx, within)
	defer stop()
	cut := context.AfterFunc(soon, func() { conn.Close() })
	var read bytes.Buffer
	_, err := greeting(bufio.NewReader(io.TeeReader(conn, &read)))
	switch {
	case !cut() && ctx.Err() != nil:
		err = ctx.Err()
	case soon.Err() != nil:
		err = fmt.Errorf("nothing has answered in %s", view.Lasts(within))
	case err == nil:
		return struct {
			io.Reader
			io.WriteCloser
		}{io.MultiReader(&read, conn), conn}, nil
	}
	conn.Close()
	return nil, err
}
