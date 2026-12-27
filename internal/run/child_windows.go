package run

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"unicode/utf16"

	"golang.org/x/sys/windows"
)

// command does what a shell does when a name is typed: Windows itself starts only programs, no batch files as they need it and no
// scripts.
func command(args []string) (*exec.Cmd, error) {
	name := args[0]
	path, err := find(name, false)
	if err != nil {
		return nil, err
	}
	if program(path) || batch(path) {
		return start(path, args)
	}
	by, err := interpreter(path)
	if err != nil {
		return nil, cannotRun(name, err.Error())
	}
	if len(by) == 0 {
		return nil, cannotRun(name, "Windows does not know how, and its first line names no program. Name the program that reads it, as in pwsh -File "+name)
	}
	with, err := find(by[0], true)
	if err != nil || !program(with) && !batch(with) {
		return nil, cannotRun(name, fmt.Sprintf("its first line asks for %s, which is not in PATH (the ones of WSL do not count). Install it, or name the program that reads it", by[0]))
	}
	return start(with, append(append(by, filepath.ToSlash(path)), args[1:]...))
}

func ends(path string, with ...string) bool {
	for _, w := range with {
		if strings.EqualFold(filepath.Ext(path), w) {
			return true
		}
	}
	return false
}

func program(path string) bool { return ends(path, ".exe", ".com") }

func batch(path string) bool { return ends(path, ".cmd", ".bat") }

// cygwin tells whether a program is one of Git Bash, MSYS2 or Cygwin. They have their library beside them. The bash.exe in the folder
// bin of Git has not: it hands its line on to the one in usr\bin.
func cygwin(path string) bool {
	dir, name := filepath.Split(path)
	inner := filepath.Join(dir, "..", "usr", "bin")
	if _, err := os.Stat(filepath.Join(inner, name)); err != nil {
		inner = dir
	}
	for _, dll := range []string{"msys-2.0.dll", "cygwin1.dll"} {
		if _, err := os.Stat(filepath.Join(inner, dll)); err == nil {
			return true
		}
	}
	return false
}

// start builds the command line. args begins with the name.
func start(path string, args []string) (*exec.Cmd, error) {
	path, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	line := programLine(args)
	if cygwin(path) {
		line = cygwinLine(args)
	}
	if batch(path) {
		if line, err = batchLine(path, args[1:]); err != nil {
			return nil, err
		}
		system, err := windows.GetSystemDirectory()
		if err != nil {
			return nil, err
		}
		path = filepath.Join(system, "cmd.exe")
	}
	if len(utf16.Encode([]rune(line))) > mostLine {
		return nil, fmt.Errorf("the arguments are too long: Windows takes %d characters. Put them into a file", mostLine)
	}
	return &exec.Cmd{Path: path, Args: args, SysProcAttr: &syscall.SysProcAttr{CmdLine: line}}, nil
}

// find looks for a program or a script. In PATH a script may also have a name without an ending, as Git Bash allows. notWSL leaves
// out the programs that only lead into WSL, where the paths and the machine are others.
func find(name string, notWSL bool) (string, error) {
	if strings.ContainsAny(name, `:\/`) {
		return fileAt(name, name)
	}
	system, _ := windows.GetSystemDirectory()
	for _, dir := range filepath.SplitList(os.Getenv("PATH")) {
		if dir == "" || !filepath.IsAbs(dir) {
			continue
		}
		clean := filepath.Clean(dir)
		if notWSL && (strings.EqualFold(filepath.Base(clean), "WindowsApps") || strings.EqualFold(clean, system) && strings.EqualFold(name, "bash")) {
			continue
		}
		if path, err := fileAt(filepath.Join(dir, name), name); err == nil {
			return path, nil
		}
	}
	if _, err := fileAt(`.\`+name, name); err == nil {
		return "", here(name)
	}
	return "", notThere(name)
}

// fileAt takes a path as it is or with one of the endings of PATHEXT, those first: beside gradlew.bat there is a gradlew for Linux.
func fileAt(path, name string) (string, error) {
	if found, err := exec.LookPath(path); err == nil {
		return found, nil
	}
	f, err := os.Stat(path)
	switch {
	case errors.Is(err, os.ErrNotExist), errors.Is(err, syscall.ENOTDIR):
		return "", notThere(name)
	case err != nil:
		return "", cannotRun(name, err.Error())
	case f.IsDir():
		return "", cannotRun(name, "it is a folder")
	}
	return path, nil
}

// interpreter reads the first line of a script: #!/usr/bin/env bash, #!/bin/sh -e. The folder says nothing on Windows. No name: there
// is no such line.
func interpreter(path string) ([]string, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	line, err := bufio.NewReader(io.LimitReader(f, 1024)).ReadString('\n')
	if err != nil && err != io.EOF {
		return nil, err
	}
	rest, ok := strings.CutPrefix(line, "#!")
	words := strings.Fields(rest)
	if !ok || len(words) == 0 {
		return nil, nil
	}
	base := func(p string) string { return p[strings.LastIndexAny(p, `/\`)+1:] }
	if words[0] = base(words[0]); words[0] == "env" {
		words = words[1:]
		if len(words) > 0 && words[0] == "-S" {
			words = words[1:]
		}
		if len(words) == 0 {
			return nil, nil
		}
		words[0] = base(words[0])
	}
	return words, nil
}

func hint(error) string { return "" }

// exitCode keeps all 32 bits, as in 0xC000013A after a Ctrl-C.
func exitCode(s *os.ProcessState) int64 { return int64(uint32(s.ExitCode())) }

// Pass does nothing: Windows has sent a Ctrl-C and the closing of the window to every program of the console, and there is no way to
// send one to a single program.
func (c *child) Pass(os.Signal) {}
