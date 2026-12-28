package host

// onlyAgent does not look for another agent: the controller keeps the newest one and tells the older one why it ends. That is no harm
// here, because both give the same boot mark.
func onlyAgent(string) (free func(), err error) { return func() {}, nil }
