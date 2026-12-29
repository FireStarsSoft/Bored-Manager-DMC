package agentcli

import (
	"fmt"
	"os"
	"strings"
)

// ufwConf says whether ufw is on. Everybody can read it, but only root the rules.
var ufwConf = "/etc/ufw/ufw.conf"

func ufwIsOn() bool {
	b, _ := os.ReadFile(ufwConf)
	for line := range strings.Lines(string(b)) {
		if key, value, _ := strings.Cut(strings.TrimSpace(line), "="); key == "ENABLED" {
			return strings.EqualFold(strings.Trim(strings.TrimSpace(value), `"'`), "yes")
		}
	}
	return false
}

func thisWall(_ string, port int64) wall {
	if !ufwIsOn() {
		return wall{says: fmt.Sprintf("ufw is not on here. If another firewall is, it has to let TCP port %d in.", port)}
	}
	return wall{says: "The firewall ufw is on here, and only root can see its rules.", next: "If this one is not there yet, type:",
		types: []string{fmt.Sprintf("sudo ufw allow %d/tcp comment '%s'", port, ruleName)}}
}

func oldWall(_ string, port int64, _ bool) wall {
	if !ufwIsOn() {
		return wall{}
	}
	return wall{next: fmt.Sprintf("If ufw was opened for port %d, close that again:", port), types: []string{fmt.Sprintf("sudo ufw delete allow %d/tcp", port)}}
}
