package conf

import (
	"os"
	"path/filepath"
	"regexp"
	"testing"
)

// The file for machines.d in the README fits beside the example that people copy.
func TestTheExampleForTheFolder(t *testing.T) {
	text, err := os.ReadFile(filepath.Join("..", "..", "README.md"))
	if err != nil {
		t.Fatal(err)
	}
	found := regexp.MustCompile("(?s)```toml\n# machines.d/linux-2.toml\n(.*?)```").FindSubmatch(text)
	if found == nil {
		t.Fatal("the README has no such example")
	}
	main, err := os.ReadFile(filepath.Join("..", "..", "packaging", "machines.example.toml"))
	if err != nil {
		t.Fatal(err)
	}
	path := write(t, string(main))
	beside(t, path, map[string]string{"linux-2.toml": string(found[1])})
	if m, err := LoadMachines(path); err != nil || m.node("linux-2") != 3 {
		t.Errorf("%+v, %v", m, err)
	}
}
