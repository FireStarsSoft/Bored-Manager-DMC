package door

import (
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"time"
)

// The two files that anybody in the network may have: they are dmc-agent for a new computer. They lie in this folder in that of the door, and
// whoever puts them there makes the line that installs them, which says what their hash has to be.
const (
	AgentsFolder = "agents"
	AgentLinux   = "agent-linux"
	AgentWindows = "agent-windows.exe"
)

// pages are all that there is, by the first line that asks for it. A browser could get nothing else here.
var pages = map[string]string{
	"GET /l HTTP/1.1": AgentLinux, "GET /l HTTP/1.0": AgentLinux,
	"GET /w HTTP/1.1": AgentWindows, "GET /w HTTP/1.0": AgentWindows,
}

const (
	notFound = "HTTP/1.1 404 Not Found\r\nContent-Length: 0\r\nConnection: close\r\n\r\n"
	busy     = "HTTP/1.1 503 Service Unavailable\r\nRetry-After: 60\r\nContent-Length: 0\r\nConnection: close\r\n\r\n"
	twice    = "HTTP/1.1 429 Too Many Requests\r\nContent-Type: text/plain\r\nContent-Length: %d\r\nConnection: close\r\n\r\n%s"
	found    = "HTTP/1.1 200 OK\r\nContent-Type: application/octet-stream\r\nContent-Length: %d\r\nConnection: close\r\n\r\n"
)

// twiceText is for whoever looks at the answer. The line that installs dmc-agent does not show it: it ends, and can be pasted again.
const twiceText = "This address loads dmc-agent just now, and the door gives it to one at a time. Wait until that has ended, then try again.\n"

// web answers a connection that does not begin with TLS. Only its first line is read.
func (d *Door) web(g *guest, conn *begun) {
	g.conn.SetDeadline(g.came.Add(d.o.Limits.First))
	line, _, err := firstLine(conn)
	if err != nil && !errors.Is(err, errLong) {
		return
	}
	if n := len(line); n > 0 && line[n-1] == '\r' {
		line = line[:n-1]
	}
	if name := pages[string(line)]; name != "" {
		if f, size := regular(filepath.Join(d.o.Folder, AgentsFolder, name)); f != nil {
			defer f.Close()
			d.send(g, f, size)
			return
		}
	}
	if _, err := io.WriteString(conn, notFound); err == nil {
		g.farewell()
	}
}

// regular returns nothing for what is no file.
func regular(path string) (*os.File, int64) {
	f, err := os.Open(path)
	if err != nil {
		return nil, 0
	}
	if i, err := f.Stat(); err == nil && i.Mode().IsRegular() {
		return f, i.Size()
	}
	f.Close()
	return nil, 0
}

// onePiece is what somebody has to take within Limits.Still.
const onePiece = 64 << 10

// origin is the address that a connection comes from, without its port.
func origin(c net.Conn) string {
	a := c.RemoteAddr()
	if a == nil {
		return ""
	}
	if at, err := netip.ParseAddrPort(a.String()); err == nil {
		return at.Addr().Unmap().String()
	}
	return a.String()
}

// send gives a file to somebody. He does not wait to sign in any more, so he has another limit: there are only a few at a time, one for each
// address, and each has some minutes, however slowly he reads. Who takes nothing any more loses it sooner: a computer that has lost its network
// says no goodbye, and must be able to begin again.
func (d *Door) send(g *guest, f *os.File, size int64) {
	from, no := origin(g.conn), ""
	d.mu.Lock()
	switch {
	case d.files[from]:
		no = fmt.Sprintf(twice, len(twiceText), twiceText)
	case len(d.files) >= d.o.Limits.Files:
		no = busy
	default:
		d.files[from] = true
		d.stopWaiting(g)
	}
	d.mu.Unlock()
	if no != "" {
		if _, err := io.WriteString(g.conn, no); err == nil {
			g.farewell()
		}
		return
	}
	end := time.Now().Add(d.o.Limits.File)
	next := func() {
		if at := time.Now().Add(d.o.Limits.Still); at.Before(end) {
			g.conn.SetDeadline(at)
		} else {
			g.conn.SetDeadline(end)
		}
	}
	// Linux takes more only when a third of its buffer is free, and that can grow to megabytes: far more than one piece.
	if c, ok := g.conn.(interface{ SetWriteBuffer(int) error }); ok {
		c.SetWriteBuffer(2 * onePiece)
	}
	next()
	_, err := fmt.Fprintf(g.conn, found, size)
	for left := size; err == nil && left > 0; left -= onePiece {
		next()
		_, err = io.CopyN(g.conn, f, min(left, onePiece))
	}
	if err == nil {
		next()
		// What was sent last may still be on its way for a while. The other side closes when it has all.
		g.closeWrite()
		io.Copy(io.Discard, io.LimitReader(g.conn, mostUnread))
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	delete(d.files, from)
	if err == nil {
		d.seen.files++
	}
}
