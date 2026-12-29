package link

import (
	"cmp"
	"context"
	"errors"
	"io"
	"net/netip"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"unicode"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/conf"
)

// With is how the ssh for the data of a job differs from the usual one.
type With struct {
	SSH     string   // the path of another program; empty: the usual one
	Options []string // on top of those of every ssh, and before the configuration of the user
	Command string   // fixed words of this program for over there; empty: dmc-agent job
}

// ThereWith connects as There does, once. Nothing that this ssh has started stays behind when dmc ends or is killed: that of Git starts a
// shell and another ssh.
func ThereWith(ctx context.Context, alias string, windows bool, w With) (io.ReadWriteCloser, error) {
	args, err := thereArgs(alias, cmp.Or(w.Command, Agent(windows)+" job"), w.Options)
	if err != nil {
		return nil, err
	}
	cmd, err := w.command(args...)
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	p, err := startAs(cmd, true)
	if err != nil {
		return nil, err
	}
	return p, nil
}

// Known is what the configuration of this ssh says about an alias: the lines of ssh -G. It does not connect.
func (w With) Known(ctx context.Context, alias string) (string, error) {
	if alias == "" || strings.HasPrefix(alias, "-") {
		return "", errors.New("this is no SSH alias")
	}
	usual, err := w.command()
	if err != nil {
		return "", err
	}
	cmd := exec.CommandContext(ctx, usual.Path, "-G", "--", alias)
	cmd.Env, cmd.SysProcAttr, cmd.WaitDelay = usual.Env, Apart(), grace
	out, err := cmd.Output()
	return string(out), err
}

func (w With) command(args ...string) (*exec.Cmd, error) {
	if w.SSH != "" {
		cmd := exec.Command(w.SSH, args...)
		cmd.Env = append(cmd.Environ(), "SHELL=/bin/sh") // it reads the ProxyCommand, see Passing. That of the user may have other quotes
		return cmd, nil
	}
	ssh, err := sshPath()
	if err != nil {
		return nil, err
	}
	return exec.Command(ssh, args...), nil
}

// Passing is a ProxyCommand that does what dmc connect does for a machine: it asks the door on the machine of the controller and passes on what
// comes. But no dmc on this computer has to copy it, and it goes through this ssh.
//
// A shell reads it here, and one on the controller reads what is behind the alias. Names come from files, so each word is in single quotes,
// in which a shell changes nothing.
func Passing(ssh string, l conf.Link, machine string) (string, error) {
	if home, ok := strings.CutPrefix(l.Program, "~/"); ok {
		l.Program = "$HOME/" + home // for the shell over there. The ssh of Git might put the home of this computer in the place of a ~
	}
	args, err := sshFor(l, "connect", "--pass", inQuotes(machine))
	if err != nil {
		return "", err
	}
	words := []string{inQuotes(filepath.ToSlash(ssh))}
	for _, a := range args {
		words = append(words, inQuotes(a))
	}
	command := strings.Join(words, " ")
	if machine == "" || strings.HasPrefix(machine, "-") || strings.Contains(command, `\`) || strings.ContainsFunc(command, unicode.IsControl) {
		return "", errors.New("a name in the configuration cannot be in a command")
	}
	return "ProxyCommand=" + strings.ReplaceAll(command, "%", "%%"), nil // ssh reads the % first
}

// inQuotes is quoted without a backslash: ssh counts the quotes of an option too, and for it one before a quote takes that away.
func inQuotes(word string) string { return "'" + strings.ReplaceAll(word, "'", `'"'"'`) + "'" }

// Straight are the options for an ssh that goes to a place itself. Whoever has named that place can only name one at which nobody gets in: the
// configuration of the user still says under which name the key of the server is known, and here a server with another key, or with one that
// is not known, is never asked about. It is refused.
func Straight(at netip.AddrPort) []string {
	return []string{"-o", "ProxyCommand=none", "-o", "HostName=" + at.Addr().String(), "-o", "Port=" + strconv.Itoa(int(at.Port())),
		"-o", "StrictHostKeyChecking=yes", "-o", "CheckHostIP=no"}
}

// Name is how a person knows this ssh.
func (w With) Name() string { return cmp.Or(w.SSH, "ssh") }
