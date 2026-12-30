// Package module runs a plugin's WebAssembly module. Like a script, a module can calculate and ask, and
// nothing else: it sees the same functions, objects and problems, and api describes how it talks. It
// becomes machine code in one process and runs in another, because the first takes much more memory, and
// must be able to end without anybody noticing.
package module

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"slices"
	"syscall"

	"github.com/tetratelabs/wazero"
	wasm "github.com/tetratelabs/wazero/api"
	"github.com/tetratelabs/wazero/imports/wasi_snapshot_preview1"

	"github.com/zackpollard/firstline/internal/plugin/api"
)

// Unpack takes a module out of its packing. The server never does this, so a file that unpacks to more
// than there's room for only ends a plugin's process.
func Unpack(packed []byte) ([]byte, error) {
	r, err := gzip.NewReader(bytes.NewReader(packed))
	if err != nil {
		return nil, crash("the module has to be packed with gzip")
	}
	// The packing ends with the size, so there's one piece of memory and no garbage. If that's a lie,
	// the file is refused and nothing worse.
	size := binary.LittleEndian.Uint32(packed[len(packed)-4:])
	if size > api.ModuleSize {
		return nil, crash("a module can have up to %d MB", api.ModuleSize>>20)
	}
	out := make([]byte, size)
	if _, err := io.ReadFull(r, out); err != nil {
		return nil, crash("the module's packing is damaged")
	}
	if n, err := r.Read(make([]byte, 1)); n != 0 || !errors.Is(err, io.EOF) {
		return nil, crash("the module's packing is damaged")
	}
	return out, nil
}

// Program is a module that can run, in as many sessions as somebody opens.
type Program struct {
	engine wazero.Runtime
	code   wazero.CompiledModule
	room   *room
	quiet  *quiet // after Share
}

// Compile makes machine code of a module and runs nothing of it. A file can claim to be larger than any
// memory and the engine believes it, so this belongs into a process that may end.
func Compile(file []byte) ([]byte, error) {
	k := &kept{}
	if _, err := prepare(file, k); err != nil {
		return nil, err
	}
	return k.made, nil
}

// Load gets a module ready with the machine code that Compile made of it. It makes none itself, so if
// that code is another module's, or damaged, this fails. Share comes next.
func Load(file, machine []byte) (*Program, error) {
	if machine == nil {
		machine = []byte{}
	}
	k := &kept{have: machine}
	p, err := prepare(file, k)
	if err == nil && !k.good {
		return nil, ErrNotKept
	}
	return p, err
}

// prepare gives the module to the engine and looks at what it wants and has.
func prepare(file []byte, k *kept) (p *Program, err error) {
	defer func() {
		if r := recover(); r != nil { // the engine's way to say that it can't go on
			why, ok := r.(error)
			if !ok {
				why = fmt.Errorf("%v", r)
			}
			p, err = nil, k.failed(why)
		}
	}()
	ctx := context.Background()
	// The features are a promise, so they're named and don't follow the engine's own. Debug information
	// would name the line of a crash, and could take more memory than the module itself.
	c := wazero.NewRuntimeConfigCompiler().WithCoreFeatures(wasm.CoreFeaturesV2).WithDebugInfoEnabled(false).
		WithMemoryLimitPages(api.ModuleMemory / page).WithCompilationCache(k.cache())
	p = &Program{engine: wazero.NewRuntimeWithConfig(ctx, c), room: &room{most: math.MaxInt64}}
	if _, err := wasi_snapshot_preview1.Instantiate(ctx, p.engine); err != nil {
		return nil, err
	}
	b := p.engine.NewHostModuleBuilder(api.ModuleImports)
	for _, f := range api.Imports {
		b = b.NewFunctionBuilder().WithGoModuleFunction(ours[f.Name], types(f.In), types(f.Out)).Export(f.Name)
	}
	if _, err := b.Instantiate(ctx); err != nil {
		return nil, err
	}
	if p.code, err = p.engine.CompileModule(ctx, file); err != nil {
		return nil, k.failed(err)
	}
	if err := p.fits(file); err != nil {
		return nil, err
	}
	return p, nil
}

// failed says what it means that the engine can't go on. Somebody else has compiled this file already if
// there's machine code of it, so then the file isn't at fault.
func (k *kept) failed(err error) error {
	switch {
	case k.have != nil:
		return ErrNotKept
	case errors.Is(err, syscall.ENOMEM) || errors.Is(err, syscall.EPERM):
		return crash("it needs too much memory to compile")
	}
	return crash("it isn't a module that Firstline can run: %s", err)
}

// types reads the names in api.Imports.
func types(names []string) (out []wasm.ValueType) {
	for _, name := range names {
		out = append(out, map[string]wasm.ValueType{"i32": wasm.ValueTypeI32, "i64": wasm.ValueTypeI64}[name])
	}
	return out
}

// fits checks what the module wants to be given and what it has. Otherwise one that's made for a later
// Firstline would be installed, and then crash at every call.
func (p *Program) fits(file []byte) error {
	functions := p.code.ImportedFunctions()
	if importsIn(file) != len(functions) {
		return crash("the module imports a memory, a table or a variable. It can only import functions")
	}
	for _, f := range functions {
		from, name, _ := f.Import()
		var have wasm.FunctionDefinition
		if m := p.engine.Module(from); m != nil {
			have = m.ExportedFunctionDefinitions()[name]
		}
		switch {
		case have == nil && from == api.ModuleImports:
			return crash("the module needs %.60s.%.60s, which this Firstline doesn't have. A newer one may", from, name)
		case have == nil:
			return crash("the module needs %.60s.%.60s, which Firstline doesn't have", from, name)
		case !slices.Equal(f.ParamTypes(), have.ParamTypes()) || !slices.Equal(f.ResultTypes(), have.ResultTypes()):
			return crash("the module takes %s.%s for something else than it is", from, name)
		}
	}
	has := p.code.ExportedFunctions()
	if has["_start"] != nil && has["_initialize"] == nil {
		return crash("the module is built as a program, and it has to be a library. In Go that's -buildmode=c-shared, in Rust crate-type = [\"cdylib\"], and in C -mexec-model=reactor")
	}
	if f := has[api.ModuleExport]; f == nil || !slices.Equal(f.ParamTypes(), types([]string{"i32", "i32"})) || len(f.ResultTypes()) > 0 {
		return crash("the module doesn't export %s(i32, i32)", api.ModuleExport)
	}
	if p.code.ExportedMemories()["memory"] == nil {
		return crash("the module doesn't export its memory")
	}
	return nil
}

// importsIn counts all the imports of a file that the engine found good. The engine itself only tells
// about functions and memories.
func importsIn(file []byte) int {
	for b := file[8:]; len(b) > 0; {
		size, n := binary.Uvarint(b[1:])
		if b[0] == 2 {
			count, _ := binary.Uvarint(b[1+n:])
			return int(count)
		}
		b = b[1+n+int(size):]
	}
	return 0
}

func crash(format string, a ...any) error { return &api.Crash{Text: fmt.Sprintf(format, a...)} }
