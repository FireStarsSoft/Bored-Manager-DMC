// Package install has only tests: of install.sh and install.ps1, with a server on this computer in the place of GitHub, and of the files that
// packaging/release.sh makes. They run the lines of the README, and write only into folders of their own.
package install

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// This test program stands in for the programs of a release: such a copy has these words at its end, with a name and a version behind them.
const mark = "\nthis is the stand-in "

// standIn reads these words. Those of the test program itself stand further from its end.
func standIn(program []byte) (name, version string, ok bool) {
	_, words, ok := strings.Cut(string(program[max(0, len(program)-100):]), mark)
	name, version, _ = strings.Cut(words, " ")
	return name, version, ok
}

func TestMain(m *testing.M) {
	if strings.TrimSuffix(filepath.Base(os.Args[0]), ".exe") == "curl" { // for a Linux without it
		os.Exit(curl(os.Args[1:]))
	}
	if self, err := os.Executable(); err == nil {
		if b, err := os.ReadFile(self); err == nil {
			if name, version, ok := standIn(b); ok {
				os.Exit(program(name, version, os.Args[1:]))
			}
		}
	}
	os.Exit(m.Run())
}

// built is a program of a release.
func built(t *testing.T, name, version string) []byte {
	t.Helper()
	self, err := os.ReadFile(os.Args[0])
	if err != nil {
		t.Fatal(err)
	}
	return append(self, mark+name+" "+version...)
}

// given is the exit code of the installer of the stand-in for dmc-agent.
const given = 7

func program(name, version string, args []string) int {
	switch strings.Join(args, " ") {
	case "version":
		if version == "broken" {
			return 3
		}
		fmt.Printf("%s %s, protocol 1, test/test\n", name, version)
	case "install":
		if !isTerminal(os.Stdin) || !isTerminal(os.Stdout) {
			fmt.Printf("%s %s installs, and nobody can be asked\n", name, version)
			return given
		}
		fmt.Printf("%s %s asks: ", name, version)
		answer, _ := bufio.NewReader(os.Stdin).ReadString('\n')
		fmt.Printf("it was told <%s>\n", strings.TrimSpace(answer))
		return given
	case "work":
		fmt.Println("at work")
		io.Copy(io.Discard, os.Stdin)
	default:
		return 2
	}
	return 0
}

// curl knows what the two lines and the script give it, and does with it what the real one does.
func curl(args []string) int {
	var url, to, write, proto, further string
	fail := false
	for len(args) > 0 {
		word := args[0]
		args = args[1:]
		switch word {
		case "-fsSL":
			fail = true
		case "-sSL":
		case "--proto", "--proto-redir", "--connect-timeout", "--speed-limit", "--speed-time", "-w", "-o":
			switch word {
			case "--proto":
				proto = strings.TrimPrefix(args[0], "=")
			case "--proto-redir":
				further = strings.TrimPrefix(args[0], "=")
			case "-w":
				write = args[0]
			case "-o":
				to = args[0]
			}
			args = args[1:]
		default:
			if strings.HasPrefix(word, "-") || url != "" {
				fmt.Fprintln(os.Stderr, "curl: this stand-in does not know", word)
				return 2
			}
			url = word
		}
	}
	if proto != "" && !strings.HasPrefix(url, proto+"://") {
		fmt.Fprintln(os.Stderr, "curl: (1) Protocol not supported or disabled")
		return 1
	}
	status := 0
	code := func() int {
		away := errors.New("another protocol")
		a, err := (&http.Client{Timeout: time.Minute, CheckRedirect: func(r *http.Request, _ []*http.Request) error {
			if further != "" && r.URL.Scheme != further {
				return away
			}
			return nil
		}}).Get(url)
		if errors.Is(err, away) {
			fmt.Fprintln(os.Stderr, "curl: (1) Protocol not supported or disabled")
			return 1
		}
		if err != nil {
			fmt.Fprintln(os.Stderr, "curl: (7) Failed to connect")
			return 7
		}
		defer a.Body.Close()
		if status = a.StatusCode; fail && status >= 400 {
			fmt.Fprintln(os.Stderr, "curl: (22) The requested URL returned error:", status)
			return 22
		}
		var out io.Writer = os.Stdout
		if to != "" {
			f, err := os.Create(to)
			if err != nil {
				return 23
			}
			defer f.Close()
			out = f
		}
		if _, err := io.Copy(out, a.Body); errors.Is(err, io.ErrUnexpectedEOF) {
			fmt.Fprintln(os.Stderr, "curl: (18) transfer closed with bytes remaining to read")
			return 18
		}
		return 0
	}()
	fmt.Print(strings.NewReplacer(`\n`, "\n", "%{http_code}", fmt.Sprintf("%03d", status)).Replace(write))
	return code
}
