package memory

// Test modules are assembled here byte by byte instead of being checked in as binaries. Each
// one is a WASI command (export _start, export memory); the WAT it encodes is written next to it.

const (
	wasmI32 = 0x7f
	wasmI64 = 0x7e
)

func wasmULEB(v uint64) []byte {
	var out []byte
	for {
		b := byte(v & 0x7f)
		v >>= 7
		if v != 0 {
			out = append(out, b|0x80)
			continue
		}
		return append(out, b)
	}
}

func wasmSLEB(v int64) []byte {
	var out []byte
	for {
		b := byte(v & 0x7f)
		v >>= 7
		if (v == 0 && b&0x40 == 0) || (v == -1 && b&0x40 != 0) {
			return append(out, b)
		}
		out = append(out, b|0x80)
	}
}

func wasmVec(items ...[]byte) []byte {
	out := wasmULEB(uint64(len(items)))
	for _, item := range items {
		out = append(out, item...)
	}
	return out
}

func wasmName(s string) []byte { return append(wasmULEB(uint64(len(s))), s...) }

func wasmSection(id byte, body []byte) []byte {
	return append(append([]byte{id}, wasmULEB(uint64(len(body)))...), body...)
}

func wasmFuncType(params []byte, results []byte) []byte {
	return append(append([]byte{0x60}, append(wasmULEB(uint64(len(params))), params...)...), append(wasmULEB(uint64(len(results))), results...)...)
}

type wasmImport struct {
	module, field string
	typeIndex     uint32
}

type wasmData struct {
	offset int64
	bytes  string
}

// wasmModule is a module with imported functions, one memory, and a _start function of type
// index startType whose body (without the end byte) is code.
type wasmModule struct {
	types     [][]byte
	imports   []wasmImport
	startType uint32
	memPages  uint32
	code      []byte
	data      []wasmData
}

func (m wasmModule) bytes() []byte {
	out := []byte("\x00asm\x01\x00\x00\x00")
	out = append(out, wasmSection(1, wasmVec(m.types...))...)
	var imports [][]byte
	for _, imp := range m.imports {
		imports = append(imports, append(append(append(wasmName(imp.module), wasmName(imp.field)...), 0x00), wasmULEB(uint64(imp.typeIndex))...))
	}
	out = append(out, wasmSection(2, wasmVec(imports...))...)
	out = append(out, wasmSection(3, wasmVec(wasmULEB(uint64(m.startType))))...)
	out = append(out, wasmSection(5, wasmVec(append([]byte{0x00}, wasmULEB(uint64(m.memPages))...)))...)
	start := append(append(wasmName("_start"), 0x00), wasmULEB(uint64(len(m.imports)))...)
	memory := append(append(wasmName("memory"), 0x02), 0x00)
	out = append(out, wasmSection(7, wasmVec(start, memory))...)
	body := append(append([]byte{0x00}, m.code...), 0x0b) // no locals
	out = append(out, wasmSection(10, wasmVec(append(wasmULEB(uint64(len(body))), body...)))...)
	if len(m.data) > 0 {
		var segments [][]byte
		for _, d := range m.data {
			expr := append(append([]byte{0x41}, wasmSLEB(d.offset)...), 0x0b)
			segments = append(segments, append(append([]byte{0x00}, expr...), wasmName(d.bytes)...))
		}
		out = append(out, wasmSection(11, wasmVec(segments...))...)
	}
	return out
}

func i32Const(v int64) []byte { return append([]byte{0x41}, wasmSLEB(v)...) }
func i64Const(v int64) []byte { return append([]byte{0x42}, wasmSLEB(v)...) }
func wasmCall(index uint32) []byte {
	return append([]byte{0x10}, wasmULEB(uint64(index))...)
}
func wasmOps(parts ...[]byte) []byte {
	var out []byte
	for _, p := range parts {
		out = append(out, p...)
	}
	return out
}

var (
	wasmI32Store = []byte{0x36, 0x02, 0x00}
	wasmI32Load  = []byte{0x28, 0x02, 0x00}
	wasmDrop     = []byte{0x1a}
)

// echoModule copies up to 1024 bytes of stdin to stdout:
//
//	(import "wasi_snapshot_preview1" "fd_read" (func (param i32 i32 i32 i32) (result i32)))
//	(import "wasi_snapshot_preview1" "fd_write" (func (param i32 i32 i32 i32) (result i32)))
//	iov{buf=64,len=1024} at 0; fd_read(0, 0, 1, 8); iov.len = nread; fd_write(1, 0, 1, 12)
func echoModule() []byte {
	return wasmModule{
		types:     [][]byte{wasmFuncType([]byte{wasmI32, wasmI32, wasmI32, wasmI32}, []byte{wasmI32}), wasmFuncType(nil, nil)},
		imports:   []wasmImport{{"wasi_snapshot_preview1", "fd_read", 0}, {"wasi_snapshot_preview1", "fd_write", 0}},
		startType: 1, memPages: 1,
		code: wasmOps(i32Const(0), i32Const(64), wasmI32Store, i32Const(4), i32Const(1024), wasmI32Store,
			i32Const(0), i32Const(0), i32Const(1), i32Const(8), wasmCall(0), wasmDrop,
			i32Const(4), i32Const(8), wasmI32Load, wasmI32Store,
			i32Const(1), i32Const(0), i32Const(1), i32Const(12), wasmCall(1), wasmDrop),
	}.bytes()
}

// loopModule never returns: (loop br 0).
func loopModule() []byte {
	return wasmModule{types: [][]byte{wasmFuncType(nil, nil)}, startType: 0, memPages: 1, code: []byte{0x03, 0x40, 0x0c, 0x00, 0x0b}}.bytes()
}

// bigMemoryModule declares 2000 pages (125 MiB) of memory, over the 64 MiB cap.
func bigMemoryModule() []byte {
	return wasmModule{types: [][]byte{wasmFuncType(nil, nil)}, startType: 0, memPages: 2000}.bytes()
}

// growModule asks for 2000 more pages and exits with 1 when memory.grow refuses (-1).
//
//	(proc_exit (i32.eq (memory.grow (i32.const 2000)) (i32.const -1)))
func growModule() []byte {
	return wasmModule{
		types:     [][]byte{wasmFuncType([]byte{wasmI32}, nil), wasmFuncType(nil, nil)},
		imports:   []wasmImport{{"wasi_snapshot_preview1", "proc_exit", 0}},
		startType: 1, memPages: 1,
		code: wasmOps(i32Const(2000), []byte{0x40, 0x00}, i32Const(-1), []byte{0x46}, wasmCall(0)),
	}.bytes()
}

// openModule calls path_open(3 = /bundle, 0, path, oflags, rights) and exits with its errno:
//
//	(proc_exit (path_open 3 0 16 len oflags rights 0 0 1024))
func openModule(path string, oflags, rights int64) []byte {
	pathOpen := wasmFuncType([]byte{wasmI32, wasmI32, wasmI32, wasmI32, wasmI32, wasmI64, wasmI64, wasmI32, wasmI32}, []byte{wasmI32})
	return wasmModule{
		types:     [][]byte{pathOpen, wasmFuncType([]byte{wasmI32}, nil), wasmFuncType(nil, nil)},
		imports:   []wasmImport{{"wasi_snapshot_preview1", "path_open", 0}, {"wasi_snapshot_preview1", "proc_exit", 1}},
		startType: 2, memPages: 1,
		code: wasmOps(i32Const(3), i32Const(0), i32Const(16), i32Const(int64(len(path))), i32Const(oflags), i64Const(rights), i64Const(0), i32Const(0), i32Const(1024),
			wasmCall(0), wasmCall(1)),
		data: []wasmData{{16, path}},
	}.bytes()
}

// socketModule tries to accept a connection on fd and exits with the errno:
//
//	(proc_exit (sock_accept fd 0 1024))
func socketModule(fd int64) []byte {
	return wasmModule{
		types:     [][]byte{wasmFuncType([]byte{wasmI32, wasmI32, wasmI32}, []byte{wasmI32}), wasmFuncType([]byte{wasmI32}, nil), wasmFuncType(nil, nil)},
		imports:   []wasmImport{{"wasi_snapshot_preview1", "sock_accept", 0}, {"wasi_snapshot_preview1", "proc_exit", 1}},
		startType: 2, memPages: 1,
		code: wasmOps(i32Const(fd), i32Const(0), i32Const(1024), wasmCall(0), wasmCall(1)),
	}.bytes()
}

// hostImportModule needs a host function nobody provides: (import "env" "connect").
func hostImportModule() []byte {
	return wasmModule{
		types:     [][]byte{wasmFuncType([]byte{wasmI32}, []byte{wasmI32}), wasmFuncType(nil, nil)},
		imports:   []wasmImport{{"env", "connect", 0}},
		startType: 1, memPages: 1,
	}.bytes()
}

// writeModule opens path like openModule, then writes 4 bytes to the descriptor it got (or to
// stdin when the open failed) and exits with fd_write's errno:
//
//	(drop (path_open 3 0 16 len oflags rights 0 fdflags 1024))
//	iov{buf=16,len=4} at 1032; (proc_exit (fd_write (i32.load 1024) 1032 1 1040))
func writeModule(path string, oflags, rights, fdflags int64) []byte {
	pathOpen := wasmFuncType([]byte{wasmI32, wasmI32, wasmI32, wasmI32, wasmI32, wasmI64, wasmI64, wasmI32, wasmI32}, []byte{wasmI32})
	fdWrite := wasmFuncType([]byte{wasmI32, wasmI32, wasmI32, wasmI32}, []byte{wasmI32})
	return wasmModule{
		types: [][]byte{pathOpen, fdWrite, wasmFuncType([]byte{wasmI32}, nil), wasmFuncType(nil, nil)},
		imports: []wasmImport{{"wasi_snapshot_preview1", "path_open", 0}, {"wasi_snapshot_preview1", "fd_write", 1},
			{"wasi_snapshot_preview1", "proc_exit", 2}},
		startType: 3, memPages: 1,
		code: wasmOps(i32Const(3), i32Const(0), i32Const(16), i32Const(int64(len(path))), i32Const(oflags), i64Const(rights), i64Const(0), i32Const(fdflags), i32Const(1024),
			wasmCall(0), wasmDrop,
			i32Const(1032), i32Const(16), wasmI32Store, i32Const(1036), i32Const(4), wasmI32Store,
			i32Const(1024), wasmI32Load, i32Const(1032), i32Const(1), i32Const(1040), wasmCall(1), wasmCall(2)),
		data: []wasmData{{16, path}},
	}.bytes()
}
