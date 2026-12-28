package host

import (
	"fmt"
	"os"
	"testing"
)

func TestOnlyOneAgent(t *testing.T) {
	name := fmt.Sprintf(`Local\dmc-test-%d`, os.Getpid()) // not the one of a real agent
	free, err := claim(name)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := claim(name); err == nil {
		t.Error("two agents")
	}
	free()
	if free, err = claim(name); err != nil {
		t.Fatalf("the first one has ended: %v", err)
	}
	free()
}
