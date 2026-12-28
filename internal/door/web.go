package door

import (
	"errors"
	"io"
)

const notFound = "HTTP/1.1 404 Not Found\r\nContent-Length: 0\r\nConnection: close\r\n\r\n"

// web answers a connection that does not begin with TLS. Only its first line is read, and there is nothing here that a browser could get.
func (d *Door) web(g *guest, conn *begun) {
	g.conn.SetDeadline(g.came.Add(d.o.Limits.First))
	if _, _, err := firstLine(conn); err != nil && !errors.Is(err, errLong) {
		return
	}
	if _, err := io.WriteString(conn, notFound); err == nil {
		g.farewell()
	}
}
