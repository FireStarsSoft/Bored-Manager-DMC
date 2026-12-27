// Command dmc is the whole program: the commands, the screen, the controller, the agent and the way in over SSH.
package main

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/FireStarsSoft/DevMachinesController/internal/cli"
)

func main() {
	os.Exit(cli.Main(words(os.Args, terminal(os.Stdin) && terminal(os.Stdout)), os.Stdin, os.Stdout, os.Stderr))
}

// words are those behind the name of the program. Under its long name it opens the screen when there is nothing else and somebody
// looks at it. A script gets the short help instead.
func words(args []string, terminal bool) []string {
	if len(args) == 0 {
		return nil
	}
	name := strings.TrimSuffix(strings.ToLower(filepath.Base(args[0])), ".exe")
	if len(args) == 1 && terminal && name == "devmachinescontroller" {
		return []string{"screen"}
	}
	return args[1:]
}

func terminal(f *os.File) bool {
	i, err := f.Stat()
	return err == nil && i.Mode()&os.ModeCharDevice != 0
}
