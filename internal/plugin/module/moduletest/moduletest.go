// Package moduletest makes small modules byte by byte, for the tests of whatever runs one. They compile
// in no time, and can do what no compiler would let an author do.
package moduletest

import (
	"bytes"
	"compress/gzip"
	"encoding/binary"
	"slices"
)

// Module is what a file has beside what every module needs: it imports call and take, exports firstline
// and its memory, and has the types below.
type Module struct {
	// Says are heads with their bodies. The module says them one after the other at every call, whatever
	// it's asked, and never looks at an answer.
	Says [][2]string
	// Data is more to have in the memory, at Heads. A module has either this or Says.
	Data string
	// Then is code that follows Says.
	Then []byte
	// First is the code of _initialize. Without any it isn't there.
	First []byte
	// Imports are more of them, made with Function or by hand.
	Imports [][]byte
	// Also are more names under which a function is exported that does nothing.
	Also []string
	// Pages is the memory at the start, in units of 64 KB. Left out, it's what Says needs.
	Pages int
}

// These are the types that a function can have here.
const (
	Call  byte = iota // four i32, and returns an i64
	Take              // two i32
	Empty             // nothing
	Exit              // one i32
	Four              // four i32, and returns an i32. Many of WASI's are like that
	Clock             // as WASI's clock_time_get
)

var shapes = []byte{
	6,
	0x60, 4, i32, i32, i32, i32, 1, i64,
	0x60, 2, i32, i32, 0,
	0x60, 0, 0,
	0x60, 1, i32, 0,
	0x60, 4, i32, i32, i32, i32, 1, i32,
	0x60, 3, i32, i64, i32, 1, i32,
}

const (
	i32, i64 = 0x7f, 0x7e
	// Heads begins where a module keeps what it says.
	Heads = 1024
)

// Function is the import of one. The first of these has number 2 in code, after call and take.
func Function(from, name string, shape byte) []byte {
	return slices.Concat(text(from), text(name), []byte{0, shape})
}

// Some code, to put together.
var (
	Trap    = []byte{0}
	Forever = []byte{0x03, 0x40, 0x0c, 0, 0x0b} // loop, and back to its beginning
	Drop    = []byte{0x1a}
)

// Const puts a number on the stack.
func Const(n int32) []byte { return binaryOf(0x41, n) }

func binaryOf(op byte, n int32) []byte {
	b := []byte{op}
	for ; n >= 64 || n < -64; n >>= 7 {
		b = append(b, byte(n)|0x80)
	}
	return append(b, byte(n)&0x7f)
}

// Run calls a function with these numbers.
func Run(function byte, with ...int32) []byte {
	var b []byte
	for _, n := range with {
		b = append(b, Const(n)...)
	}
	return append(b, 0x10, function)
}

// Grow asks for that many more pages, and traps if there are none.
func Grow(pages int32) []byte {
	return slices.Concat(Const(pages), []byte{0x40, 0}, Const(-1), []byte{0x46, 0x04, 0x40, 0, 0x0b})
}

// Touch writes one byte into each page up to that one, so that the memory is there and not only promised.
func Touch(pages int32) []byte {
	const local = 0 // the length of the head, which isn't needed any more
	return slices.Concat(
		Const(0), []byte{0x21, local, 0x03, 0x40}, // from page 0 on
		[]byte{0x20, local}, Const(16), []byte{0x74}, Const(1), []byte{0x3a, 0, 0}, // at its beginning a 1
		[]byte{0x20, local}, Const(1), []byte{0x6a, 0x22, local}, Const(pages), []byte{0x48, 0x0d, 0, 0x0b})
}

// Bytes are the file.
func (m Module) Bytes() []byte {
	said, code := []byte(m.Data), []byte(nil)
	for _, s := range m.Says {
		at := int32(Heads + len(said))                                                              //nolint:gosec // these are small
		code = append(code, Run(0, at, int32(len(s[0])), at+int32(len(s[0])), int32(len(s[1])))...) //nolint:gosec // these are small
		code = append(code, Drop...)
		said = append(said, s[0]+s[1]...)
	}
	code = append(code, m.Then...)
	pages := m.Pages
	if pages == 0 {
		pages = (Heads+len(said))>>16 + 1
	}
	imports := append([][]byte{Function("firstline_1", "call", Call), Function("firstline_1", "take", Take)}, m.Imports...)
	first := 0
	for _, i := range imports {
		kind := 1 + int(i[0]) // behind the first name
		if kind += 1 + int(i[kind]); i[kind] == 0 {
			first++
		}
	}
	exports := [][]byte{slices.Concat(text("firstline"), []byte{0}, number(first)), slices.Concat(text("memory"), []byte{2, 0})}
	if m.First != nil {
		exports = append(exports, slices.Concat(text("_initialize"), []byte{0}, number(first+1)))
	}
	for _, name := range m.Also {
		exports = append(exports, slices.Concat(text(name), []byte{0}, number(first+2)))
	}
	return slices.Concat([]byte("\x00asm\x01\x00\x00\x00"),
		section(1, shapes), section(2, list(imports)), section(3, []byte{3, Take, Empty, Empty}), section(5, []byte{1, 0}, number(pages)),
		section(7, list(exports)), section(10, []byte{3}, body(code), body(m.First), body(nil)),
		section(11, []byte{1, 0}, Const(Heads), []byte{0x0b}, number(len(said)), said))
}

// Pack is how a module's file comes.
func Pack(file []byte) []byte {
	var b bytes.Buffer
	w := gzip.NewWriter(&b)
	_, _ = w.Write(file)
	_ = w.Close()
	return b.Bytes()
}

func number(n int) []byte { return binary.AppendUvarint(nil, uint64(n)) } //nolint:gosec // never negative

func text(s string) []byte { return append(number(len(s)), s...) }

func list(all [][]byte) []byte { return slices.Concat(number(len(all)), slices.Concat(all...)) }

func body(code []byte) []byte {
	b := slices.Concat([]byte{0}, code, []byte{0x0b})
	return append(number(len(b)), b...)
}

func section(id byte, parts ...[]byte) []byte {
	b := slices.Concat(parts...)
	return slices.Concat([]byte{id}, number(len(b)), b)
}
