package agentcli

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	"golang.org/x/sys/windows/registry"
)

// firewallKey has the rules of the firewall, one in each value. Everybody can read it.
const firewallKey = `SYSTEM\CurrentControlSet\Services\SharedAccess\Parameters\FirewallPolicy\FirewallRules`

func firewallRules() ([]string, error) {
	k, err := registry.OpenKey(registry.LOCAL_MACHINE, firewallKey, registry.QUERY_VALUE)
	if err != nil {
		return nil, err
	}
	defer k.Close()
	names, err := k.ReadValueNames(-1)
	if err != nil {
		return nil, err
	}
	var all []string
	for _, name := range names {
		if text, _, err := k.GetStringValue(name); err == nil {
			all = append(all, text)
		}
	}
	return all, nil
}

// inbound is what the rules say about connections to a program at a port.
type inbound struct {
	open    bool     // from everywhere, in every network
	partly  []string // else: where a rule that opens it counts, such as Private
	blocked bool     // this wins over all that open it
	ours    bool     // there is one with our name
}

// readRules looks for the rules that name this program. One for every program does not count: it is not known what it is for.
func readRules(rules []string, program string, port int64) (in inbound) {
	for _, text := range rules {
		of := map[string][]string{}
		for part := range strings.SplitSeq(text, "|") {
			if key, value, ok := strings.Cut(part, "="); ok {
				of[key] = append(of[key], value)
			}
		}
		is := func(key, value string) bool {
			return slices.ContainsFunc(of[key], func(v string) bool { return strings.EqualFold(v, value) })
		}
		if !is("Dir", "In") || !is("Active", "TRUE") {
			continue
		}
		in.ours = in.ours || is("Name", ruleName)
		if program == "" || !is("App", program) || len(of["Protocol"]) > 0 && !is("Protocol", "6") {
			continue
		}
		every := true // the rule is for this port, or for all
		for key, values := range of {
			if strings.HasPrefix(key, "LPort") {
				every = false
				for _, v := range values {
					if holdsPort(v, port) {
						every = true
					}
				}
				if every {
					break
				}
			}
		}
		if !every {
			continue
		}
		if is("Action", "Block") {
			in.blocked = true
			continue
		}
		if !is("Action", "Allow") {
			continue
		}
		where := slices.Clone(of["Profile"])
		for key := range of {
			if strings.HasPrefix(key, "RA4") {
				where = append(where, "some addresses")
				break
			}
		}
		if len(where) == 0 {
			in.open = true
		}
		in.partly = append(in.partly, where...)
	}
	return in
}

// holdsPort reads one port, or some of them as 7000-8000.
func holdsPort(text string, port int64) bool {
	from, to, some := strings.Cut(text, "-")
	if !some {
		to = from
	}
	a, err1 := strconv.ParseInt(from, 10, 64)
	b, err2 := strconv.ParseInt(to, 10, 64)
	return err1 == nil && err2 == nil && a <= port && port <= b
}

const asAdministrator = "Type this in a terminal that was started as administrator:"

func thisWall(program string, port int64) wall {
	rules, err := firewallRules()
	if err != nil {
		return wall{says: fmt.Sprintf("The rules of the firewall cannot be read: %v.", err), next: "If there is none for this program yet: " + asAdministrator, types: []string{addRule(program, port)}}
	}
	return wallOf(readRules(rules, program, port), program, port)
}

func wallOf(in inbound, program string, port int64) wall {
	switch {
	case in.blocked: // Windows writes such a rule when somebody closes its question
		return wall{says: "A rule of the Windows firewall blocks this program, so nobody can come in.", next: "The first of these takes away all rules of this program, the second opens it. " + asAdministrator,
			types: []string{`netsh advfirewall firewall delete rule name=all program="` + program + `"`, addRule(program, port)}}
	case in.open:
		return wall{says: "The Windows firewall has a rule that lets others come to this program."}
	case len(in.partly) > 0:
		slices.Sort(in.partly)
		return wall{says: "The Windows firewall lets others come to this program only for: " + strings.Join(slices.Compact(in.partly), ", ") + ".", next: "To let them in from every network of this computer: " + asAdministrator,
			types: []string{addRule(program, port)}}
	}
	return wall{says: "The Windows firewall has no rule for this program yet, so nobody can come in.", next: asAdministrator, types: []string{addRule(program, port)}}
}

// addRule opens the firewall for this program and this port, and for nothing else. Who asks can be in another network than this computer, behind
// a router, so it is not only for the nearest one. The agent itself takes only whom it was asked for.
func addRule(program string, port int64) string {
	return fmt.Sprintf(`netsh advfirewall firewall add rule name="%s" dir=in action=allow program="%s" protocol=TCP localport=%d`, ruleName, program, port)
}

func oldWall(program string, port int64, off bool) wall {
	rules, err := firewallRules()
	return oldWallOf(err != nil || readRules(rules, program, port).ours, port, off)
}

// oldWallOf takes away our rule, when there may be one: for every port when direct connections are off, else only for the port of before.
func oldWallOf(ours bool, port int64, off bool) wall {
	drop := `netsh advfirewall firewall delete rule name="` + ruleName + `"`
	switch {
	case !ours:
		return wall{}
	case off:
		return wall{next: "The rule in the Windows firewall can go too. " + asAdministrator, types: []string{drop}}
	}
	return wall{next: fmt.Sprintf("A rule for port %d in the Windows firewall can go. ", port) + asAdministrator, types: []string{fmt.Sprintf("%s protocol=TCP localport=%d", drop, port)}}
}
