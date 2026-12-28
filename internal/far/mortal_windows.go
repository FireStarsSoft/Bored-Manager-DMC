package far

import (
	"net"
	"time"
)

// giveUp: Windows sends what has not arrived only a few times again, and that takes less than half a minute.
func giveUp(*net.TCPConn, time.Duration) {}
