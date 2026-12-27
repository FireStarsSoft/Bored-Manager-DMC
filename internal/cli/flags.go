package cli

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/FireStarsSoft/DevMachinesController/internal/conf"
)

// newFlags makes the flags of a command. What goes wrong is said by parse.
func newFlags(name string) *flag.FlagSet {
	f := flag.NewFlagSet(name, flag.ContinueOnError)
	f.SetOutput(io.Discard)
	f.Usage = func() {}
	return f
}

// parse reads the flags and the words of a command. ok is false when that ends the command, with this code.
func (c command) parse(f *flag.FlagSet, args []string, s streams) (word string, code int, ok bool) {
	word, err := c.read(f, args)
	switch {
	case errors.Is(err, flag.ErrHelp):
		c.help(f, s.out)
		return "", codeOK, false
	case err != nil:
		s.say("%v", err)
		return "", codeWrong, false
	}
	return word, codeOK, true
}

var errTooMany = errors.New("one word too many")

// read reads flags before and behind the one word that a command may take, as in dmc wait j142 --wait 9m.
func (c command) read(f *flag.FlagSet, args []string) (word string, err error) {
	for {
		if err := f.Parse(args); err != nil {
			if errors.Is(err, flag.ErrHelp) {
				return "", err
			}
			return "", fmt.Errorf("%s: %s", c.name, wrongFlag(f, err))
		}
		if f.NArg() == 0 {
			break
		}
		if word != "" || !strings.HasPrefix(c.words, "<") {
			return "", fmt.Errorf("%s: %q is %w", c.name, f.Arg(0), errTooMany)
		}
		if word = f.Arg(0); word == "" {
			break
		}
		args = f.Args()[1:]
	}
	if word == "" && strings.HasPrefix(c.words, "<") {
		return "", fmt.Errorf("%s: %s is missing: dmc %s %s", c.name, c.words, c.name, c.words)
	}
	return word, nil
}

func (c command) help(f *flag.FlagSet, w io.Writer) {
	usage := "Usage: dmc " + c.name + " [flags]"
	if c.words != "" {
		usage += " " + c.words
	}
	fmt.Fprintf(w, "%s\n\n%s.\n", usage, strings.ToUpper(c.about[:1])+c.about[1:])
	first := true
	f.VisitAll(func(g *flag.Flag) {
		if g.Usage == notYet {
			return
		}
		if first {
			fmt.Fprintln(w)
			first = false
		}
		value, about := flag.UnquoteUsage(g)
		head := fmt.Sprintf("  %-22s ", strings.TrimSpace("--"+g.Name+" "+value))
		for _, line := range wrap(about, 80-25) {
			fmt.Fprintf(w, "%-25s%s\n", head, line)
			head = ""
		}
	})
	if c.more != "" {
		fmt.Fprint(w, "\n"+c.more)
	}
}

// wrongFlag says what is wrong with the flags. For one that is not known it names the one that was probably meant.
func wrongFlag(f *flag.FlagSet, err error) string {
	name, unknown := strings.CutPrefix(err.Error(), "flag provided but not defined: -")
	if !unknown {
		// Package flag writes one dash, and every text here two.
		return strings.NewReplacer("for flag -", "for --", "for -", "for --", "argument: -", "argument: --").Replace(err.Error())
	}
	var known []string
	f.VisitAll(func(g *flag.Flag) { known = append(known, g.Name) })
	if right := conf.Near(name, known); right != "" {
		return fmt.Sprintf("there is no flag --%s; did you mean --%s?", name, right)
	}
	return fmt.Sprintf("there is no flag --%s; dmc %s --help lists them", name, f.Name())
}

// given names the first of these flags that stands on the command line, or nothing.
func given(f *flag.FlagSet, names ...string) (found string) {
	f.Visit(func(g *flag.Flag) {
		for _, n := range names {
			if g.Name == n && found == "" {
				found = n
			}
		}
	})
	return found
}

// notYet is the text of flags that are planned: they are known, so that nobody looks for another name, and refused.
const notYet = "not in this version"

var (
	errMax     = errors.New(notYet + ": name a number")
	cpuNumber  = regexp.MustCompile(`^[0-9]{1,6}(\.[0-9]{1,3})?$`)
	memNumber  = regexp.MustCompile(`^([0-9]{1,8}(?:\.[0-9]{1,3})?)([gGmM])$`)
	bareNumber = regexp.MustCompile(`^[0-9.]+$`)
)

// readCPUs reads threads as thousandths: 8, 1.5.
func readCPUs(text string) (int64, error) {
	if text == "max" {
		return 0, errMax
	}
	if !cpuNumber.MatchString(text) {
		return 0, errors.New("write threads as 8 or 1.5")
	}
	n, err := strconv.ParseFloat(text, 64)
	if err == nil && n == 0 {
		err = errors.New("it has to be above zero")
	}
	return int64(n*1000 + 0.5), err
}

// readMem reads memory as bytes: 6g is 6 GiB, 1536m is as many MiB.
func readMem(text string) (int64, error) {
	if text == "max" {
		return 0, errMax
	}
	m := memNumber.FindStringSubmatch(text)
	if m == nil {
		if bareNumber.MatchString(text) { // for docker these are bytes, and people mean GiB
			return 0, fmt.Errorf("say the unit: %sg for GiB, %sm for MiB", text, text)
		}
		return 0, errors.New("write memory as 6g for GiB or 1536m for MiB")
	}
	n, err := strconv.ParseFloat(m[1], 64)
	if err == nil && n == 0 {
		err = errors.New("it has to be above zero")
	}
	unit := float64(1 << 20)
	if strings.EqualFold(m[2], "g") {
		unit = 1 << 30
	}
	return int64(n*unit + 0.5), err
}

// lasting is a flag for a time such as 9m. It is not changed when the flag is not there.
func lasting(f *flag.FlagSet, name, about string, least time.Duration, to *time.Duration) {
	f.Func(name, about, func(text string) error {
		d, err := time.ParseDuration(text)
		if err != nil {
			return errors.New("write a time as 30s, 9m or 2h")
		}
		if d < least {
			return fmt.Errorf("at least %s", least)
		}
		*to = d
		return nil
	})
}

// list is a flag that can stand there several times, or once with commas.
func list(f *flag.FlagSet, name, about string, to *[]string) {
	f.Func(name, about, func(text string) error {
		for one := range strings.SplitSeq(text, ",") {
			if one = strings.TrimSpace(one); one == "" {
				return errors.New("a name is empty")
			}
			*to = append(*to, one)
		}
		return nil
	})
}
