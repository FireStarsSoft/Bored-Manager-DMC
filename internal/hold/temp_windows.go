package hold

// mountedIn is for Linux. Here a drive that is mounted in a folder looks like a junction, and is left alone like one.
func mountedIn(string) (string, error) { return "", nil }
