package setup

import (
	"encoding/xml"
	"fmt"
	"io"
	"strings"
)

// task is what matters of a task of Windows. The task scheduler leaves out what is as usual when it is asked, so an empty field means that.
type task struct {
	Triggers []struct {
		UserID  string `xml:"UserId"`
		Enabled string
	} `xml:"Triggers>LogonTrigger"`
	Principal struct {
		UserID    string `xml:"UserId"`
		LogonType string
		RunLevel  string
	} `xml:"Principals>Principal"`
	Settings struct {
		MultipleInstancesPolicy    string
		DisallowStartIfOnBatteries string
		StopIfGoingOnBatteries     string
		ExecutionTimeLimit         string
		Enabled                    string
	}
	Exec struct {
		Command, Arguments string
	} `xml:"Actions>Exec"`
}

func readTask(text string) (t task, err error) {
	d := xml.NewDecoder(strings.NewReader(text))
	// The text says that it is UTF-16, and schtasks prints it in the code page of the terminal.
	d.CharsetReader = func(_ string, r io.Reader) (io.Reader, error) { return r, nil }
	return t, d.Decode(&t)
}

// right tells whether the task starts this, at the sign-in and with the rights of a normal user, and lets it run for as long as it likes. One
// that is turned off is right too: somebody has done that in the menu of the icon.
func (t task) right(command, arguments string) bool {
	usual := func(value, usual, want string) bool {
		if value == "" {
			value = usual
		}
		return strings.EqualFold(value, want)
	}
	return len(t.Triggers) == 1 && usual(t.Triggers[0].Enabled, "true", "true") &&
		t.Principal.LogonType == "InteractiveToken" && usual(t.Principal.RunLevel, "LeastPrivilege", "LeastPrivilege") &&
		usual(t.Settings.MultipleInstancesPolicy, "IgnoreNew", "IgnoreNew") &&
		usual(t.Settings.DisallowStartIfOnBatteries, "true", "false") && usual(t.Settings.StopIfGoingOnBatteries, "true", "false") &&
		usual(t.Settings.ExecutionTimeLimit, "PT72H", "PT0S") &&
		strings.EqualFold(t.Exec.Command, command) && t.Exec.Arguments == arguments
}

// taskText is the definition of a task that starts at the sign-in of this user, in his session and with his rights. It has no limit in time,
// never runs twice, and does not mind a battery.
func taskText(about, user, command, arguments string) string {
	quote := func(text string) string {
		var b strings.Builder
		xml.EscapeText(&b, []byte(text))
		return b.String()
	}
	return fmt.Sprintf(`<?xml version="1.0" encoding="UTF-16"?>
<Task version="1.2" xmlns="http://schemas.microsoft.com/windows/2004/02/mit/task">
  <RegistrationInfo>
    <Description>%s</Description>
  </RegistrationInfo>
  <Triggers>
    <LogonTrigger>
      <Enabled>true</Enabled>
      <UserId>%[2]s</UserId>
    </LogonTrigger>
  </Triggers>
  <Principals>
    <Principal id="Author">
      <UserId>%[2]s</UserId>
      <LogonType>InteractiveToken</LogonType>
      <RunLevel>LeastPrivilege</RunLevel>
    </Principal>
  </Principals>
  <Settings>
    <MultipleInstancesPolicy>IgnoreNew</MultipleInstancesPolicy>
    <DisallowStartIfOnBatteries>false</DisallowStartIfOnBatteries>
    <StopIfGoingOnBatteries>false</StopIfGoingOnBatteries>
    <AllowStartOnDemand>true</AllowStartOnDemand>
    <Enabled>true</Enabled>
    <ExecutionTimeLimit>PT0S</ExecutionTimeLimit>
  </Settings>
  <Actions Context="Author">
    <Exec>
      <Command>%[3]s</Command>
      <Arguments>%[4]s</Arguments>
    </Exec>
  </Actions>
</Task>
`, quote(about), quote(user), quote(command), quote(arguments))
}
