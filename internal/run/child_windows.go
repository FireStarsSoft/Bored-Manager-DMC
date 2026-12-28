package run

import "os"

// Pass does nothing: Windows has sent a Ctrl-C and the closing of the window to every program of the console, and there is no way to
// send one to a single program.
func (c *child) Pass(os.Signal) {}

func background() {}
