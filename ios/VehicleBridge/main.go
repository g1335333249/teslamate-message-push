package main

// #include <stdlib.h>
import "C"
import (
	"encoding/json"
	"time"
	"unsafe"
)

// One active peripheral. Delegate calls are serialized by the main queue.
// IDs prevent callbacks from operating on a replacement connection.
var active *session
var id C.int

func current(h C.int) bool { return h == id && active != nil && active.ctx.Err() == nil }

//export MileOpen
func MileOpen(vin *C.char, key unsafe.Pointer, n C.int) C.int {
	if active != nil || n != 32 {
		return 0
	}
	raw := C.GoBytes(key, n)
	defer clear(raw)
	active = openSession(C.GoString(vin), raw)
	if active == nil {
		return 0
	}
	id++
	return id
}

//export MileClose
func MileClose(h C.int) {
	if active != nil && id == h {
		active.Close()
		active = nil
	}
}

//export MileRun
func MileRun(h C.int, op *C.char, a, b C.int) C.int {
	if current(h) {
		select {
		case active.jobs <- request{C.GoString(op), int(a), int(b)}:
			return 1
		default:
		}
	}
	return 0
}

//export MileReceive
func MileReceive(h C.int, p unsafe.Pointer, n C.int) C.int {
	if current(h) && n > 0 && n <= maxPacket+2 && active.receive(C.GoBytes(p, n), time.Now()) {
		return 1
	}
	return 0
}

//export MileNext
func MileNext(h C.int, p unsafe.Pointer, n C.int) C.int {
	if !current(h) {
		return -1
	}
	select {
	case frame := <-active.tx:
		if len(frame) > int(n) {
			return -1
		}
		return C.int(copy(unsafe.Slice((*byte)(p), int(n)), frame))
	default:
		return 0
	}
}

//export MileWritten
func MileWritten(h C.int) {
	if current(h) {
		select {
		case active.ack <- struct{}{}:
		default:
			active.Close()
		}
	}
}

//export MileResult
func MileResult(h C.int) *C.char {
	if current(h) {
		select {
		case r := <-active.results:
			data, err := json.Marshal(r)
			if err != nil {
				active.Close()
				return nil
			}
			return C.CString(string(data))
		default:
		}
	}
	return nil
}

//export MileFree
func MileFree(p *C.char) { C.free(unsafe.Pointer(p)) }
func main()              {}
