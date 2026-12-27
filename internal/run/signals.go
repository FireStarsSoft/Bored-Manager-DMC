package run

import (
	"os"
	"os/signal"
	"syscall"
)

// Signals takes over the signals of this process and gives the channel for Options.Stop. Call it once, before Run.
//
// One that was ignored at the start, as under nohup or in the background of a script, is left alone: to listen would switch it on
// again, also for the work. Go keeps that only of Ctrl-C and SIGHUP.
//
// SIGPIPE goes nowhere: with somebody listening a write that nobody reads is only an error, and dmc lives on to say how the work
// ended. The work does not inherit that, as it would if the signal were ignored.
func Signals() <-chan os.Signal {
	stop := make(chan os.Signal, 8)
	for _, s := range []os.Signal{os.Interrupt, syscall.SIGTERM, syscall.SIGHUP, syscall.SIGQUIT} {
		if !signal.Ignored(s) {
			signal.Notify(stop, s)
		}
	}
	signal.Notify(make(chan os.Signal, 1), syscall.SIGPIPE)
	return stop
}
