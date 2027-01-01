package module

import (
	"context"
	"unsafe"

	"github.com/tetratelabs/wazero/experimental"
	"golang.org/x/sys/unix"
)

const (
	reserved = unix.MAP_ANON | unix.MAP_PRIVATE | unix.MAP_NORESERVE
	writable = unix.PROT_READ | unix.PROT_WRITE
)

// spare is how much memory this process can still get, up to what a module's process has. It asks for
// it and gives it back, and touches none.
func spare() (sum int64) {
	const most = 256 << 20
	for size := 64 << 20; size >= 1<<20; {
		b, err := unix.Mmap(-1, 0, size, writable, reserved)
		if err != nil {
			size /= 2
			continue
		}
		defer func() { _ = unix.Munmap(b) }()
		if sum += int64(size); sum >= most {
			break
		}
	}
	return sum
}

// memory is a module's, for one call. All its addresses are reserved at the start and become memory as
// it grows, so it never moves and nothing is copied. All of it is back the moment that the call is over.
type memory struct {
	*room
	short *bool
	whole []byte
	have  int64
}

// with gives a call its part of the room, and notes in short if it went without because others had the
// rest. What it returns has to be called at the end, because the engine gives back only what it had
// begun to use.
func (r *room) with(ctx context.Context, short *bool) (context.Context, func()) {
	m := &memory{room: r, short: short}
	return experimental.WithMemoryAllocator(ctx, m), m.Free
}

// Allocate is for the module's only memory.
func (m *memory) Allocate(_, most uint64) experimental.LinearMemory {
	if most > 0 {
		// Without addresses it can't grow, and that's an answer too.
		m.whole, _ = unix.Mmap(-1, 0, int(most), unix.PROT_NONE, reserved) //nolint:gosec // up to 64 MB
	}
	return m
}

func (m *memory) Reallocate(size uint64) []byte {
	if size > uint64(len(m.whole)) {
		return nil
	}
	if want := (int64(size) + page - 1) / page * page; want > m.have {
		more := want - m.have
		ok, crowded := m.take(more, m.have)
		if !ok {
			*m.short = *m.short || crowded
			return nil
		}
		// This takes the place of what was reserved. Making that writable would be another way, and the
		// lock doesn't let anybody do that.
		if _, err := unix.MmapPtr(-1, 0, unsafe.Pointer(&m.whole[m.have]), uintptr(more), writable, reserved|unix.MAP_FIXED); err != nil { //nolint:gosec // an address of its own
			m.used.Add(-more)
			return nil
		}
		m.have = want
	}
	return m.whole[:size:size]
}

func (m *memory) Free() {
	if m.whole != nil {
		_ = unix.Munmap(m.whole)
		m.used.Add(-m.have)
		m.whole, m.have = nil, 0
	}
}
