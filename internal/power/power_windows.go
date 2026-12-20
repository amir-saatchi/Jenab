package power

import (
	"errors"
	"fmt"
	"sync"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	powrprof   = windows.NewLazySystemDLL("powrprof.dll")
	procReg    = powrprof.NewProc("PowerRegisterSuspendResumeNotification")
	procUnreg  = powrprof.NewProc("PowerUnregisterSuspendResumeNotification")
	callbackFn = sync.OnceValue(func() uintptr { return windows.NewCallback(callback) })
)

// deviceNotifySubscribeParameters is DEVICE_NOTIFY_SUBSCRIBE_PARAMETERS.
type deviceNotifySubscribeParameters struct {
	Callback uintptr
	Context  uintptr
}

const deviceNotifyCallback = 2 // DEVICE_NOTIFY_CALLBACK

var (
	// reg serializes registering and unregistering; it guards handle and
	// params. mu guards handler alone, and is all the callback takes, so
	// an unregister, which may wait for a callback in progress, never
	// waits for a lock that callback needs.
	reg     sync.Mutex
	mu      sync.Mutex
	handler func(Event)
	handle  uintptr
	// params stays in Go memory Windows holds a pointer to while it is
	// registered, so it is a global, never moved or collected.
	params deviceNotifySubscribeParameters
)

// callback is the DEVICE_NOTIFY_CALLBACK_ROUTINE. Windows calls it on a
// thread of its own; the handler must not block.
func callback(context, typ, setting uintptr) uintptr {
	if e, ok := event(typ); ok {
		mu.Lock()
		f := handler
		mu.Unlock()
		if f != nil {
			f(e)
		}
	}
	return 0
}

// Watch calls f on each suspend and resume until stop is called. One
// Watch at a time: a second one before stop is an error. f is called on
// a thread of Windows' and must not block.
func Watch(f func(Event)) (stop func(), err error) {
	reg.Lock()
	defer reg.Unlock()
	if handle != 0 {
		return nil, errors.New("power: already watched")
	}
	if err := procReg.Find(); err != nil {
		return nil, fmt.Errorf("power: %w", errors.Join(errors.ErrUnsupported, err))
	}
	params.Callback = callbackFn()
	var h uintptr
	r, _, _ := procReg.Call(deviceNotifyCallback, uintptr(unsafe.Pointer(&params)), uintptr(unsafe.Pointer(&h)))
	if r != 0 {
		return nil, fmt.Errorf("power: PowerRegisterSuspendResumeNotification: %w", windows.Errno(r))
	}
	handle = h
	mu.Lock()
	handler = f
	mu.Unlock()
	var once sync.Once
	return func() {
		once.Do(func() {
			reg.Lock()
			defer reg.Unlock()
			mu.Lock()
			handler = nil
			mu.Unlock()
			procUnreg.Call(handle)
			handle = 0
		})
	}, nil
}
