package internal

import (
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

const module = "github.com/FireStarsSoft/Bored-Manager-DMC/"

// bus is the library that speaks to the desktop of Linux.
const bus = "github.com/godbus/dbus/v5"

// may lists, for each package, what it may import beside the standard library. cli puts everything together, so it may import all.
var may = map[string][]string{
	"internal/sched":      {},
	"internal/view":       {},
	"internal/golden":     {},
	"internal/pin":        {},
	"internal/speed":      {"internal/view"},
	"internal/wire":       {"internal/view"},
	"internal/conf":       {"internal/sched", "internal/pin", "github.com/BurntSushi/toml"},
	"internal/store":      {"internal/view", "golang.org/x/sys"},
	"internal/read":       {"internal/view", "golang.org/x/sys"},
	"internal/link":       {"internal/wire", "internal/view", "internal/conf", "internal/speed", "golang.org/x/sys"},
	"internal/door":       {"internal/pin", "internal/link", "internal/wire", "internal/view", "internal/speed"},
	"internal/site":       {"internal/conf", "internal/door", "internal/link", "internal/sched", "internal/view", "internal/wire", "golang.org/x/sys"},
	"internal/far":        {"internal/pin", "internal/link", "internal/wire", "internal/view", "internal/speed"},
	"internal/agent":      {"internal/read", "internal/wire", "internal/view", "internal/link"},
	"internal/host":       {"internal/agent", "internal/far", "internal/speed", "internal/pin", "internal/read", "internal/wire", "internal/view", "internal/link", "internal/conf", "golang.org/x/sys"},
	"internal/setup":      {"internal/hold", "internal/tray", "internal/host", "internal/far", "internal/pin", "internal/conf", "internal/view", "golang.org/x/sys"},
	"internal/board":      {"internal/sched", "internal/view", "internal/wire", "internal/conf", "internal/store"},
	"internal/controller": {"internal/board", "internal/sched", "internal/view", "internal/wire", "internal/conf", "internal/store"},
	"internal/program":    {"golang.org/x/sys"},
	"internal/hold":       {"internal/conf", "internal/program", "internal/view", "golang.org/x/sys"},
	"internal/run":        {"internal/wire", "internal/view", "internal/link", "internal/program", "internal/hold", "golang.org/x/sys"},
	"internal/tui":        {"internal/view", "golang.org/x/sys"},
	"internal/tray":       {"internal/host", "internal/conf", "internal/view", "internal/wire", "golang.org/x/sys", bus}, // bus: see TestWhoHasTheBus
	"internal/page":       {"internal/host", "internal/pin", "internal/view"},
	"internal/agentcli":   {"internal/program", "internal/setup", "internal/hold", "internal/tray", "internal/page", "internal/host", "internal/read", "internal/far", "internal/pin", "internal/conf", "internal/view", "internal/wire", "golang.org/x/sys"},
	"cmd/dmc":             {"internal/cli"},
	"cmd/dmc-agent":       {"internal/agentcli"},
}

// It reads the files themselves, so it also sees those of the other systems.
func TestWhoMayImportWhom(t *testing.T) {
	err := filepath.WalkDir("..", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return err
		}
		rel, err := filepath.Rel("..", filepath.Dir(path))
		if err != nil {
			return err
		}
		pkg := filepath.ToSlash(rel)
		allowed, known := may[pkg]
		if pkg == "internal/cli" {
			return nil
		}
		if !known {
			t.Errorf("%s: package %s is not in the list", path, pkg)
			return nil
		}
		f, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.ImportsOnly)
		if err != nil {
			return err
		}
		for _, i := range f.Imports {
			name, _ := strconv.Unquote(i.Path.Value)
			own, inside := strings.CutPrefix(name, module)
			if first, _, _ := strings.Cut(name, "/"); !inside && !strings.Contains(first, ".") {
				continue // the standard library
			}
			if !slices.ContainsFunc(allowed, func(a string) bool { return own == a || strings.HasPrefix(own, a+"/") }) {
				t.Errorf("%s: %s must not import %s", path, pkg, name)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// dmc-agent runs on computers that have no business with the rest: nothing that it brings with it may be that.
func TestWhatTheAgentBringsWithIt(t *testing.T) {
	seen := map[string]bool{}
	var walk func(string)
	walk = func(pkg string) {
		for _, p := range may[pkg] {
			if strings.HasPrefix(p, "internal/") && !seen[p] {
				seen[p] = true
				walk(p)
			}
		}
	}
	walk("cmd/dmc-agent")
	if !seen["internal/agent"] || !seen["internal/far"] {
		t.Fatal("dmc-agent is not in the list")
	}
	for _, p := range []string{"internal/cli", "internal/controller", "internal/door", "internal/site", "internal/board", "internal/store", "internal/tui", "internal/run"} {
		if seen[p] {
			t.Errorf("dmc-agent brings %s with it", p)
		}
	}
}

// Only dmc-agent has it, and only the one for Linux: it stands in files that nothing else builds, of a package that dmc does not have.
func TestWhoHasTheBus(t *testing.T) {
	has := 0
	err := filepath.WalkDir("..", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") {
			return err
		}
		f, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.ImportsOnly)
		if err != nil {
			return err
		}
		dir := filepath.ToSlash(filepath.Dir(path))
		for _, i := range f.Imports {
			name, _ := strconv.Unquote(i.Path.Value)
			switch {
			case strings.HasPrefix(name, "github.com/godbus/"):
				has++
				if dir != "../internal/tray" || !strings.HasSuffix(path, "_linux.go") && !strings.HasSuffix(path, "_linux_test.go") {
					t.Errorf("%s imports %s", path, name)
				}
			case name == module+"internal/tray" && dir != "../internal/agentcli" && dir != "../internal/setup", name == module+"internal/agentcli" && dir != "../cmd/dmc-agent" && !strings.HasSuffix(path, "_test.go"):
				t.Errorf("%s imports %s, and only dmc-agent has that", path, name)
			}
		}
		return nil
	})
	if err != nil || has == 0 {
		t.Fatalf("%d files import it, %v", has, err)
	}
}
