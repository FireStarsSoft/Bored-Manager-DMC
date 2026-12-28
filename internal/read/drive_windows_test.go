package read

import (
	"encoding/binary"
	"testing"
)

// described makes a STORAGE_DEVICE_DESCRIPTOR as Windows gives it, with the texts behind its fixed part. "" is a text that is not there.
func described(bus uint32, vendor, product string) []byte {
	b := make([]byte, 36)
	binary.LittleEndian.PutUint32(b[24:], 0x7777) // the serial number: next to the bus, and no part of the answer
	binary.LittleEndian.PutUint32(b[28:], bus)
	for i, text := range []string{vendor, product} {
		if text != "" {
			binary.LittleEndian.PutUint32(b[12+4*i:], uint32(len(b)))
			b = append(b, text+"\x00"...)
		}
	}
	return b
}

func TestWhatADeviceSays(t *testing.T) {
	outside := described(17, "", "Example 990")
	binary.LittleEndian.PutUint32(outside[12:], uint32(len(outside)))
	binary.LittleEndian.PutUint32(outside[16:], 1<<31)
	open := described(11, "", "Example 870")
	yes, no := []byte{12, 0, 0, 0, 12, 0, 0, 0, 1, 0, 0, 0}, []byte{12, 0, 0, 0, 12, 0, 0, 0, 0, 0, 0, 0}
	for _, c := range []struct {
		what    string
		said    []byte
		seeks   []byte
		bus     uint32
		product string
		ok      bool
		kind    string
	}{
		{"NVMe", described(17, "", "Example 990 "), no, 17, "Example 990", true, "nvme"},
		{"SSD", described(11, "", "Example 870"), no, 11, "Example 870", true, "ssd"},
		{"HDD", described(11, "Example ", "16TB"), yes, 11, "Example 16TB", true, "hdd"},
		{"the maker tells a virtual one", described(10, "QEMU", "HARDDISK"), yes, 10, "QEMU HARDDISK", true, ""},
		{"the product too", described(10, "Msft    ", "Virtual Disk    "), yes, 10, "Msft Virtual Disk", true, ""},
		{"texts outside of the answer", outside, no, 17, "", true, "nvme"},
		{"a text without an end", open[:len(open)-1], no, 11, "Example 870", true, "ssd"},
		{"too short", described(17, "", "")[:31], no, 0, "", false, ""},
		{"no answer", nil, no, 0, "", false, ""},
		{"nothing about seeks", described(17, "", "Example 990"), nil, 17, "Example 990", true, ""},
		{"too short about seeks", described(17, "", "Example 990"), no[:8], 17, "Example 990", true, ""},
	} {
		if bus, product, ok := device(c.said); bus != c.bus || product != c.product || ok != c.ok {
			t.Errorf("%s: bus %d, %q, %v", c.what, bus, product, ok)
		}
		if got := kindFrom(func(about uint32) []byte { return map[uint32][]byte{aboutDevice: c.said, aboutSeeks: c.seeks}[about] }); got != c.kind {
			t.Errorf("%s: %q, want %q", c.what, got, c.kind)
		}
	}
}

// What the reader reports is what the device of the folder says.
func TestTheKindOfThisDrive(t *testing.T) {
	folder := t.TempDir()
	at, err := lookAt(Drive{Folder: folder})
	if err != nil {
		t.Fatal(err)
	}
	ask, done := questions(at)
	want := kindFrom(ask)
	done()
	if want == "" {
		t.Skipf("Windows does not say it of %+v", at)
	}
	var seen []Seen
	r, err := Here(Options{Drives: func() []Drive { return []Drive{{Name: "d", Folder: folder, Home: true}} }, Saw: func(l []Seen) { seen = l }})
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	r.Read(t.Context(), false) // the first round is never whole
	if len(seen) != 1 || seen[0].Kind != want {
		t.Errorf("%+v, want %s", seen, want)
	}
}
