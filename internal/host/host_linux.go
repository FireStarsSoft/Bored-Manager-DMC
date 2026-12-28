package host

import "context"

// StartSSH is nil: the ssh server here is a service of the system, and systemd starts it again.
var StartSSH func(context.Context) error

// KeepAwake is nil: whoever owns a computer with Linux that goes to sleep by itself turns that off.
var KeepAwake func() (free func(), err error)

// onlyAgent does not look for another agent: the controller keeps the newest one and tells the older one why it ends. That is no harm
// here, because both give the same boot mark.
func onlyAgent(string) (free func(), err error) { return func() {}, nil }
