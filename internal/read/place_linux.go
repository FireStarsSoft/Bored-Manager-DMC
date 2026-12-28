package read

import (
	"os"
)

var lookHere, kindHere = theSys.lookAt, theSys.linuxKind

func placesHere() []string { return builtIn(mounts(theSys.text("/proc/self/mountinfo"))) }

func placeOf(folder string) (Place, error) { return theSys.placeOf(folder) }

func (f sys) placeOf(folder string) (Place, error) {
	if _, err := os.Stat(folder); err != nil {
		return Place{}, err
	}
	at, err := f.lookAt(Drive{Folder: folder})
	if err != nil {
		return Place{}, err
	}
	p := Place{At: at.at, ID: at.device, Size: at.size, Free: at.free}
	for _, m := range mounts(f.text("/proc/self/mountinfo")) {
		if m.at == at.at {
			p.ID, p.Far, p.Memory = m.id(), m.far(), m.memory()
		}
	}
	if !p.Far {
		p.Kind = f.linuxKind(at)
	}
	return p, nil
}
