package tray

import (
	_ "embed"
	"encoding/base64"
	"fmt"
	"strconv"
	"strings"
	"sync"
)

// The pictures. Each has a shape of its own, not only a colour.
const (
	Idle   = "idle"   // connected, and no job is here
	Busy   = "job"    // a job is here: its block has moved into the D
	Paused = "paused" // this computer takes no new job
	Lost   = "lost"   // no controller, or no agent
)

// sizes are those that a picture was drawn in: a taskbar at 100, 125, 150 and 200 percent. Nothing else is as sharp there.
var sizes = []int{16, 20, 24, 32}

// iconsText has every picture in every size, one on each line: the name, the size, and a PNG. TestPictures draws them.
//
//go:embed icons.txt
var iconsText string

type pictureKey struct {
	name string
	size int
}

var pngs = sync.OnceValue(func() map[pictureKey][]byte {
	list := map[pictureKey][]byte{}
	for line := range strings.Lines(iconsText) {
		words := strings.Fields(line)
		size, err := strconv.Atoi(words[1])
		b, wrong := base64.StdEncoding.DecodeString(words[2])
		if err != nil || wrong != nil {
			panic(fmt.Sprintf("icons.txt, %s %s: %v, %v", words[0], words[1], err, wrong)) // it was made with this program
		}
		list[pictureKey{words[0], size}] = b
	}
	return list
})

// picture returns a PNG in the size that fits best where one of so many pixels is wanted: the next larger one, because a picture that is
// made smaller loses less than one that is made larger.
func picture(name string, wanted int) (b []byte, size int) {
	for _, size = range sizes {
		if size >= wanted {
			break
		}
	}
	return pngs()[pictureKey{name, size}], size
}
