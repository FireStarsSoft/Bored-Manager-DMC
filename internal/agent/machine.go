package agent

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/read"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/view"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/wire"
)

// machine is one that the agent watches.
type machine struct {
	wire.Watched
	*memory
	reader  read.Reader // nil: not opened yet
	fresh   time.Time   // when the reader was last told to ask Docker
	listed  bool        // Docker has said its containers since the machine is watched in this way
	trouble string      // of the last round
}

// memory is what the agent keeps about the containers of a machine. It belongs to the name: when the controller wants the machine
// read in another way, its old containers are as old as before.
type memory struct {
	// ids are those of all containers in the last round with Docker; nil: it has never answered. One that has never run can be missing
	// for a minute: Docker is not asked in every round.
	ids   []string
	ran   map[string]int64   // those of them that ran, and how often something in each was killed for memory
	tried map[string]attempt // by the ID of the container
}

// attempt is what was done about the limits of one container.
type attempt struct {
	done bool        // set, or given up: once each
	late int         // how often Docker did not answer in time
	from time.Time   // the first of these times
	to   view.Amount // what it was asked for then
	set  view.Amount // before the last one
}

// read takes one round. It opens the reader when there is none, and tries that again each time.
func (m *machine) read(ctx context.Context, open func(wire.Watched) (read.Reader, error), most time.Duration, fresh bool) (read.Round, error) {
	if m.reader == nil {
		r, err := open(m.Watched)
		if err != nil {
			return read.Round{}, err
		}
		m.reader = r
	}
	ctx, cancel := context.WithTimeout(ctx, most)
	defer cancel()
	return m.reader.Read(ctx, fresh)
}

// trouble makes the one sentence that a report may have for a machine: with two of them the controller would refuse all of it. So whatever
// keeps a machine closed goes through here. A source that has nothing to say is empty.
func trouble(sources ...string) string {
	return strings.Join(slices.DeleteFunc(sources, func(s string) bool { return s == "" }), "; ")
}

func (m *machine) close() {
	if m.reader != nil {
		m.reader.Close()
		m.reader = nil
	}
}

// saw keeps which containers there are, and forgets those that are gone.
func (m *machine) saw(r read.Round) {
	m.listed = true
	m.ids = make([]string, len(r.Containers)) // a new one: seats keep the old one
	m.ran = map[string]int64{}
	tried := map[string]attempt{}
	for i, c := range r.Containers {
		m.ids[i] = c.ID
		if c.Running {
			m.ran[c.ID] = c.OOM
		}
		if t, ok := m.tried[c.ID]; ok {
			tried[c.ID] = t
		}
	}
	m.tried = tried
}

func (m *machine) reading(r read.Round) wire.Reading {
	in := wire.Reading{Machine: m.Name, Boot: r.Boot, Docker: r.Docker, Total: r.Total, Used: r.Used, Disk: r.Disk, TempC: r.TempC}
	if m.Kind == view.KindWindows {
		in.Docker = "" // it is that of WSL, and two machines with the same one are both closed
	}
	if len(r.Drives) == 0 { // each of them has its own
		in.DiskSize = r.DiskSize
	}
	for _, d := range r.Drives {
		in.Drives = append(in.Drives, Said(d))
	}
	return in
}

// Said is what a report says of a drive: not where it is on the computer.
func Said(d read.Seen) view.Drive {
	if d.Gone != "" {
		return view.Drive{Name: d.Name, Kind: d.Kind, Gone: true}
	}
	return view.Drive{Name: d.Name, Kind: d.Kind, Size: d.Size, Free: &d.Free}
}
