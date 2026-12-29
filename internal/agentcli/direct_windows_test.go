package agentcli

import (
	"reflect"
	"strings"
	"testing"
)

func TestTheRulesOfTheFirewall(t *testing.T) {
	const program = `D:\Apps\dmc-agent\dmc-agent.exe`
	const app = `|App=` + program + `|`
	const allow = `v2.33|Action=Allow|Active=TRUE|Dir=In|Protocol=6|LPort=7444`
	for name, c := range map[string]struct {
		rules []string
		want  inbound
	}{
		"none":                    {nil, inbound{}},
		"ours":                    {[]string{"v2.33|x", allow + app + "Name=dmc-agent direct|"}, inbound{open: true, ours: true}},
		"in other letters":        {[]string{allow + strings.ToUpper(app)}, inbound{}}, // the names of the parts are always written in one way
		"the path in others":      {[]string{allow + "|App=" + strings.ToUpper(program) + "|"}, inbound{open: true}},
		"every port":              {[]string{`v2.33|Action=Allow|Active=TRUE|Dir=In` + app}, inbound{open: true}},
		"some ports":              {[]string{`v2.33|Action=Allow|Active=TRUE|Dir=In|Protocol=6|LPort=80|LPort2_10=7000-8000` + app}, inbound{open: true}},
		"another port":            {[]string{`v2.33|Action=Allow|Active=TRUE|Dir=In|Protocol=6|LPort=7445` + app}, inbound{}},
		"UDP":                     {[]string{`v2.33|Action=Allow|Active=TRUE|Dir=In|Protocol=17` + app}, inbound{}},
		"another way":             {[]string{`v2.33|Action=Allow|Active=TRUE|Dir=Out|Protocol=6` + app}, inbound{}},
		"off":                     {[]string{`v2.33|Action=Allow|Active=FALSE|Dir=In|Protocol=6|LPort=7444` + app + "Name=dmc-agent direct|"}, inbound{}},
		"another program":         {[]string{allow + `|App=C:\other.exe|`, allow + "|"}, inbound{}},
		"only in a private one":   {[]string{allow + "|Profile=Private|Profile=Domain" + app}, inbound{partly: []string{"Private", "Domain"}}},
		"only from some":          {[]string{allow + "|RA4=LocalSubnet" + app}, inbound{partly: []string{"some addresses"}}},
		"blocked in spite of one": {[]string{allow + app, `v2.33|Action=Block|Active=TRUE|Dir=In|Protocol=6|Profile=Public` + app}, inbound{open: true, blocked: true}},
	} {
		if got := readRules(c.rules, program, 7444); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: %+v, want %+v", name, got, c.want)
		}
	}

	const add = `netsh advfirewall firewall add rule name="dmc-agent direct" dir=in action=allow program="` + program + `" protocol=TCP localport=7444`
	for _, c := range []struct {
		in    inbound
		says  string
		types []string
	}{
		{inbound{}, "no rule for this program", []string{add}},
		{inbound{open: true}, "lets others come", nil},
		{inbound{partly: []string{"Private", "Private"}}, "only for: Private.", []string{add}},
		{inbound{open: true, blocked: true}, "blocks this program", []string{`netsh advfirewall firewall delete rule name=all program="` + program + `"`, add}},
	} {
		if got := wallOf(c.in, program, 7444); !strings.Contains(got.says, c.says) || !reflect.DeepEqual(got.types, c.types) {
			t.Errorf("%+v: %+v", c.in, got)
		}
	}

	// By its name the rule goes for every port. When only the port is another one, that would take the new one away too.
	const drop = `netsh advfirewall firewall delete rule name="dmc-agent direct"`
	if w := oldWallOf(true, 7444, true); len(w.types) != 1 || w.types[0] != drop {
		t.Errorf("after off: %+v", w)
	}
	if w := oldWallOf(true, 7444, false); len(w.types) != 1 || w.types[0] != drop+" protocol=TCP localport=7444" || !strings.Contains(w.next, "port 7444") {
		t.Errorf("after another port was named: %+v", w)
	}
	for _, off := range []bool{true, false} {
		if w := oldWallOf(false, 7444, off); w.says != "" || w.types != nil {
			t.Errorf("without a rule: %+v", w)
		}
	}

	// The real rules can be read by everybody, and have none for a program that is not there.
	if rules, err := firewallRules(); err != nil || len(rules) == 0 {
		t.Errorf("%d rules, %v", len(rules), err)
	}
	if w := thisWall(`C:\no\such.exe`, 7444); !strings.Contains(w.says, "no rule") {
		t.Errorf("%+v", w)
	}
}
