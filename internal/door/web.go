package door

import (
	"errors"
	"fmt"
	"io"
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
	found    = "HTTP/1.1 200 OK\r\nContent-Type: application/octet-stream\r\nContent-Length: %d\r\nConnection: close\r\n\r\n"
)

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

// send gives a file to somebody. He does not wait to sign in any more, so he has another limit: there are only a few at a time, and each has
// some minutes, however slowly he reads.
func (d *Door) send(g *guest, f *os.File, size int64) {
	d.mu.Lock()
	free := d.files < d.o.Limits.Files
	if free {
		d.files++
		d.stopWaiting(g)
	}
	d.mu.Unlock()
	if !free {
		if _, err := io.WriteString(g.conn, busy); err == nil {
			g.farewell()
		}
		return
	}
	g.conn.SetDeadline(time.Now().Add(d.o.Limits.File))
	_, err := fmt.Fprintf(g.conn, found, size)
	if err == nil {
		_, err = io.CopyN(g.conn, f, size)
	}
	if err == nil {
		// What was sent last may still be on its way for a while. The other side closes when it has all.
		g.closeWrite()
		io.Copy(io.Discard, io.LimitReader(g.conn, mostUnread))
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	d.files--
	if err == nil {
		d.seen.files++
	}
}
