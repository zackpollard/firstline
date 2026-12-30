package module

import (
	"bytes"
	"errors"
	"io"
	"reflect"
	"unsafe"

	"github.com/klauspost/compress/zstd"
	"github.com/tetratelabs/wazero"
)

// kept stands where the engine would read and write a folder. A plugin's process has no files: what one
// has made goes to the server, which hands it to the next. The engine has a place for this and doesn't
// let anybody fill it from outside, so a test holds on to the name of that field.
//
// What's kept begins with the file's name, which the engine works out from the module and the features
// of the processor. After it comes the machine code. That's four times the module, so it's packed, and
// unpacked while it's read.
type kept struct {
	have, made []byte
	// good is set once the engine has read all of have, and what it was packed with agrees.
	good bool
}

// ErrNotKept is machine code that belongs to another module, or is damaged.
var ErrNotKept = errors.New("this isn't the machine code of this module")

// Get returns the machine code, or says that there's none yet. A process that was given some never makes
// its own: it has neither the memory for that nor a limit to its time.
func (k *kept) Get(name [32]byte) (io.ReadCloser, bool, error) {
	if k.have == nil {
		return nil, false, nil
	}
	code, ok := bytes.CutPrefix(k.have, name[:])
	if !ok {
		return nil, false, ErrNotKept
	}
	r, err := zstd.NewReader(bytes.NewReader(code), zstd.WithDecoderConcurrency(1), zstd.WithDecoderLowmem(true), zstd.WithDecoderMaxWindow(window))
	if err != nil {
		return nil, false, err
	}
	return &whole{r, k}, true, nil
}

const window = 1 << 20

func (k *kept) Add(name [32]byte, r io.Reader) error {
	out := bytes.NewBuffer(name[:])
	w, err := zstd.NewWriter(out, zstd.WithEncoderConcurrency(1), zstd.WithWindowSize(window))
	if err != nil {
		return err
	}
	if _, err := io.Copy(w, r); err != nil {
		return err
	}
	err = w.Close()
	k.made = out.Bytes()
	return err
}

// Delete is what the engine does with code from another version of itself.
func (k *kept) Delete([32]byte) error { return ErrNotKept }

// whole fills what it's given, because the engine counts on that.
type whole struct {
	*zstd.Decoder
	*kept
}

func (w *whole) Read(b []byte) (int, error) { return io.ReadFull(w.Decoder, b) }

// Close looks whether anything is left. The engine reads as much as it needs, and only at the end does
// the packing say whether all of that was right.
func (w *whole) Close() error {
	_, err := w.Read(make([]byte, 1))
	w.good = err == io.EOF //nolint:errorlint // nothing wraps it, and the rest are mistakes
	w.Decoder.Close()
	return nil
}

func (k *kept) cache() wazero.CompilationCache {
	c := wazero.NewCompilationCache()
	f := reflect.ValueOf(c).Elem().FieldByName("fileCache")
	reflect.NewAt(f.Type(), unsafe.Pointer(f.UnsafeAddr())).Elem().Set(reflect.ValueOf(k)) //nolint:gosec // see above
	return c
}
