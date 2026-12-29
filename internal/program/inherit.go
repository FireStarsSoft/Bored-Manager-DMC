package program

import (
	"os"
	"strings"
)

// Disinherit is the first thing that dmc and dmc-agent do. The ssh of Windows leaves a variable to what it starts, which says of what kind its
// stdin, stdout and stderr are. An ssh of Windows that is started further down believes that of its own ones, and then nothing comes through
// it: so it was for dmc connect, which ssh starts and which starts an ssh itself. A job may use ssh too, and sshd comes from the same source,
// so dmc-agent leaves nothing to chance.
func Disinherit() {
	for _, v := range os.Environ() {
		if name, _, _ := strings.Cut(v, "="); strings.HasSuffix(name, "_POSIX_FD_STATE") {
			os.Unsetenv(name)
		}
	}
}
