package view

import (
	"path/filepath"
	"testing"

	"github.com/FireStarsSoft/DevMachinesController/internal/golden"
)

// Every file in testdata is an Answer. A change that makes this test fail breaks a reader: give the field another name, or raise
// Version.
func TestTheFormatStays(t *testing.T) {
	files, _ := filepath.Glob("testdata/*.json")
	if len(files) == 0 {
		t.Fatal("there is no file")
	}
	var all []any
	for _, name := range files {
		t.Run(filepath.Base(name), func(t *testing.T) {
			var a Answer
			golden.Trip(t, golden.File(t, name), &a)
			if a.Format != Version {
				t.Errorf("format %d, want %d", a.Format, Version)
			}
			all = append(all, a)
		})
	}
	golden.Full(t, all...)
}
