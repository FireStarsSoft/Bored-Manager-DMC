package host

// Worker is only needed on Windows: here systemd starts what is to outlive a connection.
func Worker(string) int { return 0 }
