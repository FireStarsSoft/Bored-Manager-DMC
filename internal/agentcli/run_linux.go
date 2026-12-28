package agentcli

// guarded has nothing to do here: systemd starts the service again.
func guarded(p *program) int { return serve(p) }
