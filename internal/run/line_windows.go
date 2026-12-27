package run

import (
	"fmt"
	"strings"
	"syscall"
)

// mostLine is the longest command line that Windows takes, without the zero at its end.
const mostLine = 32766

// programLine writes the arguments so that a program reads them back as they were, by the rules that nearly all follow. The quotes
// around *, ?, ~, @, {, ' and \" make no difference to those. They are for a program of Git Bash or Cygwin that sits behind a small
// starter, where [cygwin] does not see it.
func programLine(args []string) string {
	line := make([]string, len(args))
	for i, a := range args {
		e := syscall.EscapeArg(a)
		if !strings.HasPrefix(e, `"`) && strings.ContainsAny(a, `*?[]{}~@'"`) {
			ends := len(e) - len(strings.TrimRight(e, `\`))
			e = `"` + e + strings.Repeat(`\`, ends) + `"`
		}
		line[i] = e
	}
	return strings.Join(line, " ")
}

// cygwinLine is programLine for the programs of Git Bash and Cygwin. Outside quotes they read many more signs in ways of their own, a
// line break ends the argument there, and inside quotes \\ is always one \.
func cygwinLine(args []string) string {
	line := make([]string, len(args))
	for i, a := range args {
		line[i] = `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(a) + `"`
	}
	return strings.Join(line, " ")
}

// mostBatch is the longest command line that cmd.exe takes.
const mostBatch = 8191

// batchLine writes the command line of cmd.exe for a batch file. cmd.exe reads it by rules of its own, a second time where the batch
// file hands its arguments on, and then the program reads it by the usual ones. See [batchArg].
func batchLine(path string, args []string) (string, error) {
	line := `cmd.exe /e:ON /v:OFF /d /s /c "` + batchArg(path)
	for _, a := range args {
		if !batchable(a) {
			return "", fmt.Errorf("cmd.exe cannot give the argument %q to the batch file %s: put it into a file, or name the program that the batch file starts", a, path)
		}
		if plain(a) {
			line += " " + a // a batch file that compares %1 with a word does not expect quotes
		} else {
			line += " " + batchArg(a)
		}
	}
	if line += `"`; len(line) > mostBatch {
		return "", fmt.Errorf("the arguments are too long for the batch file %s: cmd.exe takes %d characters. Put them into a file", path, mostBatch)
	}
	return line, nil
}

func plain(arg string) bool {
	return arg != "" && !strings.HasSuffix(arg, `\`) && !strings.ContainsFunc(arg, func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune(`-_./\:+#$`, r))
	})
}

// batchArg puts an argument into quotes, where & | < > ^ ( ) mean nothing to cmd.exe. %NAME% is replaced even there, so behind each %
// stands a piece of a variable that is always empty, which leaves the % alone.
func batchArg(arg string) string {
	e := syscall.EscapeArg(arg + " ") // the space makes it use quotes
	e = strings.TrimSuffix(e, ` "`)
	ends := len(arg) - len(strings.TrimRight(arg, `\`)) // in front of the last quote each counts for half
	return strings.ReplaceAll(e, "%", "%%cd:~,%") + strings.Repeat(`\`, ends) + `"`
}

// batchable tells whether an argument arrives as it is. For cmd.exe a quote ends the quotes also behind a \, so what stands between
// the first and the second quote of the argument is open to it, and an odd one leaves everything behind it open. Writing "" for a
// quote would close that hole, but programs do not agree on how to read it.
func batchable(arg string) bool {
	if strings.ContainsAny(arg, "\r\n\x00") {
		return false
	}
	parts := strings.Split(arg, `"`)
	for i := 1; i < len(parts); i += 2 {
		if strings.ContainsAny(parts[i], "&|<>^()") {
			return false
		}
	}
	return len(parts)%2 == 1
}
