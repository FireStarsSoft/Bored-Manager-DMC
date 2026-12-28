package tray

import "strings"

// A menu takes a letter as a shortcut when this character stands before it. Two of them are the character itself.
func ampersands(s string) string  { return strings.ReplaceAll(s, "&", "&&") } // on Windows
func underscores(s string) string { return strings.ReplaceAll(s, "_", "__") } // on Linux
