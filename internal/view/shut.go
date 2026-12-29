package view

import "strings"

// An agent has only one field for why its computer shall get no job, so what is wrong there and what somebody there has wanted come as the same kind
// of trouble. These are the words of what was wanted.

// PausedThere begins the reason of a pause that somebody has made at the computer itself.
const PausedThere = "paused at this computer"

const replacesA, replacesB = "it puts dmc-agent ", " in its place"

// Replaces is the reason of an agent that is about to let another version take its place.
func Replaces(version string) string { return replacesA + version + replacesB }

// Wanted tells whether the trouble that an agent reports for a computer is nothing but such reasons, and whether a pause is among them. An agent
// with several reasons has a "; " between them.
func Wanted(machine, why string) (wanted, paused bool) {
	for one := range strings.SplitSeq(strings.TrimPrefix(why, machine+": "), "; ") {
		switch {
		case strings.HasPrefix(one, PausedThere):
			paused = true
		case strings.HasPrefix(one, replacesA) && strings.HasSuffix(one, replacesB):
		default:
			return false, false
		}
	}
	return true, paused
}
