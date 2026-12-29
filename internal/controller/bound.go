package controller

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/sched"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/wire"
)

// What an agent says stays in memory, and some of it in the state, which is written as a whole again and again. An agent whose key was stolen
// must not be able to fill either. So each text and each list of it that is kept has a bound, and the real ones are far below.
//
//	Hello      Machine, Version                        mostName, else the connection is refused; see greeted
//	Report     Computer                                longestHost and wire.MostAddresses, see known
//	           Readings, Troubles, NotRunning          one for each machine there is, else the report is refused
//	           Boot, Docker of a reading               mostName, else the report is refused: a part of an identity is none
//	           Drives of a reading                     conf.MostDrives, each with a name of conf.WrongDrive; see knownDrives
//	           drives in a line over time              the first conf.MostDrives names of its time, see lowest; as many in curves
//	           DiskSize of a reading                   a number, see seen
//	           Reason of a trouble                     cut to mostText
//	           Works                                   mostParts, each job once, else the report is refused
//	           Parts of a job                          the first mostParts, with their names as short makes them
//	           Drive of a job                          a name and a kind of conf.WrongDrive, else it is left out; see knownDrive
//	           Strays                                  likewise
//	           why it was refused                      cut to mostText
//	           kills by the name of a part, see kills  mostParts names of a job
//	Seen       Containers                              mostParts, each of mostName, else it is refused; see seen
//	Limited    Container, Name                         as short makes them
//	           Error                                   cut to mostText
//	           lines about one job                     the last mostLimits
const (
	// mostName is that of every name that comes from outside. The name of a container is seldom longer, and its ID has 64 bytes.
	mostName = sched.LongestName
	// mostText is enough for a sentence of an agent with an error of the system in it.
	mostText = 500
	// mostParts is more than a job can have at once: a network of Docker takes about 1,000 containers. What a job has beyond that is not
	// shown and its kills are not counted, but it is measured, because the use of a job comes as one sum.
	mostParts = 1000
	// mostLimits is how many limits of one job are kept: a container that is made again and again must not fill the state.
	mostLimits = 100
)

// short returns a name of at most mostName bytes. A longer one keeps its beginning, and gets a sum of the whole: two that differ only at their
// end stay two, and the same one is always the same, in a report as in a line about a limit.
func short(name string) string {
	if len(name) <= mostName {
		return name
	}
	sum := sha256.Sum256([]byte(name))
	end := "~" + hex.EncodeToString(sum[:8])
	return begin(name, mostName-len(end)) + end
}

// cut returns a text of at most mostText bytes, for people.
func cut(text string) string {
	if len(text) <= mostText {
		return text
	}
	const end = "..."
	return begin(text, mostText-len(end)) + end
}

// begin returns no more than so many bytes, and no half of a character. It is a copy: the rest does not stay in memory with it.
func begin(text string, most int) string {
	for most > 0 && !utf8.RuneStart(text[most]) {
		most--
	}
	return strings.Clone(text[:most])
}

// bounded brings a report within the bounds, before anybody uses it. What cannot be cut without another meaning is a problem.
func (c *Controller) bounded(r *wire.Report) (problem string) {
	if there := len(c.o.Conf.Sched.Machines); max(len(r.Readings), len(r.Troubles), len(r.NotRunning)) > there {
		return fmt.Sprintf("the report names more machines than there are: %d", there)
	}
	for i := range r.Readings {
		in := &r.Readings[i]
		in.Machine = short(in.Machine)
		if len(in.Boot) > mostName || len(in.Docker) > mostName {
			return fmt.Sprintf("the identity of %s has more than %d bytes", in.Machine, mostName)
		}
	}
	for i := range r.Troubles {
		r.Troubles[i].Machine, r.Troubles[i].Reason = short(r.Troubles[i].Machine), cut(r.Troubles[i].Reason)
	}
	for i := range r.NotRunning {
		r.NotRunning[i] = short(r.NotRunning[i])
	}
	if len(r.Works) > mostParts {
		return fmt.Sprintf("the report names more than %d jobs", mostParts)
	}
	ids := map[string]bool{}
	for i := range r.Works {
		w := &r.Works[i]
		if ids[w.ID] { // its kills would count twice
			return fmt.Sprintf("the report names the job %s twice", short(w.ID))
		}
		ids[w.ID] = true
		w.Parts = first(w.Parts, mostParts)
		for i := range w.Parts {
			p := &w.Parts[i]
			p.Kind, p.Name, p.LimitBy = short(p.Kind), short(p.Name), "" // the last one is said here and not there
		}
	}
	r.Strays = first(r.Strays, mostParts)
	for i := range r.Strays {
		r.Strays[i].Name, r.Strays[i].Job = short(r.Strays[i].Name), short(r.Strays[i].Job)
	}
	return ""
}

// first returns the first ones of a list. As in begin, the others do not stay in memory.
func first[T any](list []T, most int) []T {
	if len(list) <= most {
		return list
	}
	return append(make([]T, 0, most), list[:most]...)
}
