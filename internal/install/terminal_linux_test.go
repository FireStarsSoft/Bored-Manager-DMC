package install

import (
	"fmt"
	"os"
	"os/exec"
	"syscall"
	"testing"

	sys "golang.org/x/sys/unix"
)

func isTerminal(f *os.File) bool {
	_, err := sys.IoctlGetTermios(int(f.Fd()), sys.TCGETS)
	return err == nil
}

// alone takes the terminal of the tests away from a program.
func alone() *syscall.SysProcAttr { return &syscall.SysProcAttr{Setsid: true} }

// begin runs a command in a pseudo terminal.
func begin(t *testing.T, args, env []string, dir string) *terminal {
	fd, err := sys.Open("/dev/ptmx", sys.O_RDWR|sys.O_NOCTTY|sys.O_CLOEXEC, 0)
	if err != nil {
		t.Skip("no pseudo terminal here: ", err)
	}
	main := os.NewFile(uintptr(fd), "ptmx")
	n, err := sys.IoctlGetInt(fd, sys.TIOCGPTN)
	if err == nil {
		err = sys.IoctlSetPointerInt(fd, sys.TIOCSPTLCK, 0)
	}
	if err != nil {
		t.Fatal(err)
	}
	side, err := os.OpenFile(fmt.Sprintf("/dev/pts/%d", n), os.O_RDWR|sys.O_NOCTTY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer side.Close()
	cmd := exec.Command(args[0], args[1:]...)
	cmd.Env, cmd.Dir = env, dir
	cmd.Stdin, cmd.Stdout, cmd.Stderr = side, side, side
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Setctty: true}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	c := &terminal{in: main}
	read := c.read(main)
	t.Cleanup(func() {
		cmd.Process.Kill()
		cmd.Wait()
		main.Close()
	})
	c.wait = func() int {
		cmd.Wait()
		<-read
		return cmd.ProcessState.ExitCode()
	}
	return c
}
