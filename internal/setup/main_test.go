package setup

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/FireStarsSoft/DevMachinesController/internal/host"
)

func TestMain(m *testing.M) {
	if os.Getenv("DMC_TEST_WORDS") != "" { // what a shell makes of a line
		fmt.Println(strings.Join(os.Args[1:], "\n"))
		os.Exit(0)
	}
	if os.Getenv("DMC_TEST_SLEEP") != "" { // what a test has started to be ended
		time.Sleep(time.Minute)
		os.Exit(0)
	}
	if dir := os.Getenv("DMC_TEST_ABOVE"); dir != "" { // through one more program, as in a session
		if len(os.Args) == 1 {
			fmt.Print((&setup{Options: Options{Files: host.Files{Config: filepath.Join(dir, "agent.toml")}}}).throughServer())
			os.Exit(0)
		}
		c := exec.Command(os.Args[1], os.Args[2:]...)
		c.Stdout, c.Stderr = os.Stdout, os.Stderr
		if c.Run() != nil {
			os.Exit(1)
		}
		os.Exit(0)
	}
	if dir := os.Getenv("DMC_TEST_TURN"); dir != "" { // it has the turn until it is ended by force
		fmt.Println(turnIn(dir).take(0))
		time.Sleep(time.Minute)
		os.Exit(0)
	}
	if os.Getenv("DMC_TEST_RIGHTS") != "" { // with the rights of somebody else
		fmt.Print(RealSystem().Refuse())
		os.Exit(0)
	}
	if dir := os.Getenv("DMC_TEST_COMMAND"); dir != "" { // a command that takes a while
		os.WriteFile(filepath.Join(dir, "began"), nil, 0o600)
		time.Sleep(time.Second)
		os.Exit(0)
	}
	if dir := os.Getenv("DMC_TEST_CTRL_C"); dir != "" {
		os.Exit(interrupted(dir))
	}
	os.Exit(m.Run())
}

// interrupted is in a terminal of its own, and presses Ctrl-C there while a command runs. It ends with 0 when that ran to its end.
func interrupted(dir string) int {
	hearCtrlC()
	pressed := make(chan os.Signal, 1)
	signal.Notify(pressed, os.Interrupt)
	ended := make(chan error, 1)
	os.Setenv("DMC_TEST_COMMAND", dir)
	go func() {
		_, err := RealSystem().Run(context.Background(), os.Args[0])
		ended <- err
	}()
	most := time.After(30 * time.Second)
	for {
		if _, err := os.Stat(filepath.Join(dir, "began")); err == nil {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err := pressCtrlC(); err != nil {
		fmt.Println(err)
		return 1
	}
	select {
	case <-pressed:
	case <-most:
		fmt.Println("no Ctrl-C has come")
		return 1
	}
	if err := <-ended; err != nil {
		fmt.Println(err)
		return 1
	}
	return 0
}
