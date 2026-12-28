package agentcli

import (
	"errors"
	"os/exec"
	"syscall"
	"time"
)

// browseTime is how long xdg-open has to say that it cannot. On some desktops it lasts as long as the browser.
const browseTime = 5 * time.Second

// browse opens an address with the browser that this user has chosen.
func browse(address string) error {
	program, err := exec.LookPath("xdg-open")
	if err != nil {
		return errors.New("xdg-open is not here, which knows the browser of this desktop")
	}
	c := exec.Command(program, address)
	apart(c)
	if err := c.Start(); err != nil {
		return err
	}
	ended := make(chan error, 1)
	go func() { ended <- c.Wait() }()
	select {
	case err := <-ended:
		if err != nil {
			return errors.New("xdg-open has found none: " + err.Error())
		}
	case <-time.After(browseTime):
	}
	return nil
}

// apart gives a program a session of its own: it goes on when the one of the icon ends.
func apart(c *exec.Cmd) { c.SysProcAttr = &syscall.SysProcAttr{Setsid: true} }
