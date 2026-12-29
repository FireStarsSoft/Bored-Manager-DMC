package tray

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"testing"
)

// The shapes of the drawing. A shape tells whether a point is in it.
type shape func(x, y float64) bool

func rect(x, y, w, h, r float64) shape {
	return func(px, py float64) bool {
		if px < x || px >= x+w || py < y || py >= y+h {
			return false
		}
		dx, dy := max(x+r-px, px-(x+w-r), 0), max(y+r-py, py-(y+h-r), 0)
		return dx*dx+dy*dy <= r*r
	}
}

// stroke is a line of this width with straight ends.
func stroke(x1, y1, x2, y2, width float64) shape {
	long := math.Hypot(x2-x1, y2-y1)
	ux, uy := (x2-x1)/long, (y2-y1)/long
	return func(px, py float64) bool {
		along, beside := (px-x1)*ux+(py-y1)*uy, (py-y1)*ux-(px-x1)*uy
		return along >= 0 && along <= long && math.Abs(beside) <= width/2
	}
}

func any1(list ...shape) shape {
	return func(x, y float64) bool {
		for _, s := range list {
			if s(x, y) {
				return true
			}
		}
		return false
	}
}

// form has the measures of the drawing on a field of so many pixels. All are whole, so that no straight edge lies inside a pixel.
type form struct {
	field float64
	edge  float64 // from the edge of the field to the D
	bar   float64 // how thick the bow is; the blocks above and below have this side too
	gap   float64 // between the blocks, and from them to the bow
	// The two bars of Paused in the lower right quarter: how far they are from its sides and from its top, and how wide.
	side, top, wide float64
}

// formOf is the one for a picture of this size. 20 and 24 have their own: 16, made larger, would end between two pixels there.
func formOf(size int) form {
	switch size {
	case 20:
		return form{field: 20, edge: 3, bar: 4, gap: 1, side: 2, top: 2, wide: 2}
	case 24:
		return form{field: 24, edge: 3, bar: 4, gap: 2, side: 2, top: 3, wide: 3}
	}
	return form{field: 16, edge: 2, bar: 3, gap: 1, side: 1, top: 2, wide: 2}
}

// inner is where the bow and the middle block begin.
func (f form) inner() float64 { return f.edge + f.bar + f.gap }

// bow is the arc of the controller: two straight ends and a half ring.
func (f form) bow(x, y float64) bool {
	c := f.field / 2
	d := math.Abs(y - c)
	if x >= c {
		d = math.Hypot(x-c, y-c)
	}
	return x >= f.inner() && d >= c-f.edge-f.bar && d <= c-f.edge
}

type layer struct {
	in   shape
	fill uint32
}

func layers(name string, f form) (list []layer) {
	const blue, mint, grey, amber, red, ink, white = 0x1E6DB3, 0x6BE0BD, 0x6B7883, 0xF5B25E, 0xD93D42, 0x15212B, 0xFFFFFF
	ground := uint32(blue)
	if name == Lost {
		ground = grey
	}
	c, one, in := f.field/2, f.field/16, f.inner() // one: what is round or at an angle only gets larger
	middle := 2 * (c - in)
	list = []layer{{rect(0, 0, f.field, f.field, 3.5*one), ground},
		{any1(rect(f.edge, f.edge, f.bar, f.bar, 0), rect(f.edge, f.field-f.edge-f.bar, f.bar, f.bar, 0), f.bow), white}}
	switch name {
	case Busy:
		list = append(list, layer{rect(in, in, middle, middle, .8*one), mint})
	case Idle, Paused:
		list = append(list, layer{rect(f.edge, in, f.bar, middle, .6*one), white})
	}
	switch name {
	case Paused:
		bar := func(x float64) shape { return rect(x, c+f.top, f.wide, c-2*f.top, 0) }
		list = append(list, layer{rect(c, c, c, c, 2*one), amber}, layer{any1(bar(c+f.side), bar(f.field-f.side-f.wide)), ink})
	case Lost:
		from, to := c+2*one, f.field-2*one
		list = append(list, layer{rect(c, c, c, c, 2*one), red}, layer{any1(stroke(from, from, to, to, 1.5*one), stroke(to, from, from, to, 1.5*one)), white})
	}
	return list
}

// drawn is a picture as a browser would draw it: each shape covers a part of a pixel, and lies over what is below it.
func drawn(name string, size int) *image.NRGBA {
	const fine = 16
	f := formOf(size)
	m := image.NewNRGBA(image.Rect(0, 0, size, size))
	for py := range size {
		for px := range size {
			var r, g, b, a float64 // with the alpha in them
			for _, l := range layers(name, f) {
				in := 0
				for i := range fine * fine {
					x, y := float64(px)+(float64(i%fine)+.5)/fine, float64(py)+(float64(i/fine)+.5)/fine
					if l.in(x*f.field/float64(size), y*f.field/float64(size)) {
						in++
					}
				}
				c := float64(in) / (fine * fine)
				over := func(old float64, shift uint) float64 { return float64(l.fill>>shift&0xff)*c + old*(1-c) }
				r, g, b, a = over(r, 16), over(g, 8), over(b, 0), c+a*(1-c)
			}
			if a > 0 {
				m.SetNRGBA(px, py, color.NRGBA{byte(math.Round(r / a)), byte(math.Round(g / a)), byte(math.Round(b / a)), byte(math.Round(a * 255))})
			}
		}
	}
	return m
}

var states = []string{Idle, Busy, Paused, Lost}

// The pictures in the program are those of the drawing. DMC_DRAW=1 writes icons.txt; DMC_TRAY_PICTURES names a folder for files to look at.
func TestPictures(t *testing.T) {
	if os.Getenv("DMC_DRAW") != "" {
		var out bytes.Buffer
		for _, name := range states {
			for _, size := range sizes {
				var b bytes.Buffer
				if err := (&png.Encoder{CompressionLevel: png.BestCompression}).Encode(&b, drawn(name, size)); err != nil {
					t.Fatal(err)
				}
				fmt.Fprintf(&out, "%s %d %s\n", name, size, base64.StdEncoding.EncodeToString(b.Bytes()))
			}
		}
		if err := os.WriteFile("icons.txt", out.Bytes(), 0o644); err != nil {
			t.Fatal(err)
		}
		iconsText = out.String()
	}
	seen := map[string]string{}
	for _, name := range states {
		for _, size := range sizes {
			b, got := picture(name, size)
			m, err := png.Decode(bytes.NewReader(b))
			if err != nil || got != size {
				t.Fatalf("%s %d: size %d, %v", name, size, got, err)
			}
			want := drawn(name, size)
			if m.Bounds() != want.Bounds() {
				t.Fatalf("%s %d: %v", name, size, m.Bounds())
			}
			worst := 0
			for y := range size {
				for x := range size {
					a, b := color.NRGBAModel.Convert(m.At(x, y)).(color.NRGBA), want.NRGBAAt(x, y)
					for _, d := range []int{int(a.R) - int(b.R), int(a.G) - int(b.G), int(a.B) - int(b.B), int(a.A) - int(b.A)} {
						worst = max(worst, d, -d)
					}
				}
			}
			if worst > 1 { // of 255: another processor may round otherwise
				t.Errorf("%s in %d pixels is not as it is drawn: %d off", name, size, worst)
			}
			// Without any colour they still have to be told apart.
			grey := ""
			for y := range size {
				for x := range size {
					grey += string(rune('0' + color.GrayModel.Convert(m.At(x, y)).(color.Gray).Y/64))
				}
			}
			if other := seen[grey]; other != "" {
				t.Errorf("%s and %s look the same in %d pixels", name, other, size)
			}
			seen[grey] = name
		}
	}
	if dir := os.Getenv("DMC_TRAY_PICTURES"); dir != "" {
		sheets(t, dir)
	}
	for wanted, want := range map[int]int{0: 16, 16: 16, 17: 20, 20: 20, 24: 24, 28: 32, 32: 32, 48: 32} {
		if _, size := picture(Idle, wanted); size != want {
			t.Errorf("for %d pixels: one of %d, want %d", wanted, size, want)
		}
	}
}

// A straight edge between two pixels leaves none partly covered. Where it does not, pixels of one mixed colour lie side by side along it.
func TestSharp(t *testing.T) {
	for _, name := range states {
		pure := map[color.NRGBA]bool{{}: true}
		for _, l := range layers(name, formOf(16)) {
			pure[color.NRGBA{byte(l.fill >> 16), byte(l.fill >> 8), byte(l.fill), 0xff}] = true
		}
		for _, size := range sizes {
			b, _ := picture(name, size)
			m, err := png.Decode(bytes.NewReader(b))
			if err != nil {
				t.Fatal(err)
			}
			for _, along := range []string{"row", "column"} {
				at := func(line, i int) color.NRGBA {
					if along == "column" {
						line, i = i, line
					}
					return color.NRGBAModel.Convert(m.At(i, line)).(color.NRGBA)
				}
				for line := range size {
					for from := 0; from < size; {
						to := from + 1
						for to < size && at(line, to) == at(line, from) {
							to++
						}
						// The bow and the cross are alike on both sides of their middle, and have two such pixels there.
						middle := to-from == 2 && (from+1 == size/2 || from+1 == size*3/4)
						if to-from > 1 && !middle && !pure[at(line, from)] {
							t.Errorf("%s in %d pixels: %s %d is partly covered from %d to %d", name, size, along, line, from, to-1)
						}
						from = to
					}
				}
			}
		}
	}
}

// sheets writes each picture as it is, and one sheet with all of them eight times as large, on a light and on a dark ground.
func sheets(t *testing.T, dir string) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	write := func(name string, m image.Image) {
		var b bytes.Buffer
		if err := png.Encode(&b, m); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name), b.Bytes(), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	const scale, cell = 8, 32*8 + 16
	sheet := image.NewNRGBA(image.Rect(0, 0, cell*len(sizes)*2, cell*len(states)))
	for y, name := range states {
		for x, size := range sizes {
			b, _ := picture(name, size)
			m, err := png.Decode(bytes.NewReader(b))
			if err != nil {
				t.Fatal(err)
			}
			write(fmt.Sprintf("%s-%d.png", name, size), m)
			large := image.NewNRGBA(image.Rect(0, 0, size*scale, size*scale))
			for i := range large.Pix {
				px := i / 4 % (size * scale)
				py := i / 4 / (size * scale)
				c := color.NRGBAModel.Convert(m.At(px/scale, py/scale)).(color.NRGBA)
				large.Pix[i] = [4]byte{c.R, c.G, c.B, c.A}[i%4]
			}
			for ground, c := range []color.Color{color.NRGBA{0xF6, 0xF9, 0xFB, 0xFF}, color.NRGBA{0x20, 0x25, 0x2B, 0xFF}} {
				at := image.Rect(0, 0, cell, cell).Add(image.Pt((ground*len(sizes)+x)*cell, y*cell))
				draw.Draw(sheet, at, image.NewUniform(c), image.Point{}, draw.Src)
				draw.Draw(sheet, at.Inset(8), large, image.Point{}, draw.Over)
			}
		}
	}
	write("all.png", sheet)
}
