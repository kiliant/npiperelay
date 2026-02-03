package main

import (
	"errors"
	"io"
	"os"
	"sync"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	getOverlappedResultFunc = windows.MustLoadDLL("kernel32.dll").MustFindProc("GetOverlappedResult")
	ErrFileClosed           = errors.New("file already closed")
)

type overlappedFile struct {
	h      windows.Handle
	m      sync.Mutex
	e      []windows.Handle
	closed bool
}

func (f *overlappedFile) getEvent() (windows.Handle, error) {
	f.m.Lock()
	defer f.m.Unlock()

	if f.closed {
		return 0, ErrFileClosed
	}

	if len(f.e) == 0 {
		e, err := windows.CreateEvent(nil, 0, 0, nil)
		if err != nil {
			return 0, err
		}
		return e, nil
	}
	e := f.e[len(f.e)-1]
	f.e = f.e[:len(f.e)-1]
	return e, nil
}

func (f *overlappedFile) putEvent(e windows.Handle) {
	if e == 0 {
		return
	}
	windows.ResetEvent(e)
	f.m.Lock()
	defer f.m.Unlock()
	if !f.closed {
		f.e = append(f.e, e)
	} else {
		windows.Close(e)
	}
}

func (f *overlappedFile) asyncIo(fn func(h windows.Handle, n *uint32, o *windows.Overlapped) error) (uint32, error) {
	o := &windows.Overlapped{}
	e, err := f.getEvent()
	if err != nil {
		return 0, err
	}
	defer f.putEvent(e)
	o.HEvent = e
	var n uint32
	err = fn(f.h, &n, o)
	if err == windows.ERROR_IO_PENDING {
		r, _, err := getOverlappedResultFunc.Call(uintptr(f.h), uintptr(unsafe.Pointer(o)), uintptr(unsafe.Pointer(&n)), 1)
		if r == 0 {
			return 0, err
		}
	} else if err != nil {
		return 0, err
	}
	return n, nil
}

func (f *overlappedFile) Read(b []byte) (int, error) {
	n, err := f.asyncIo(func(h windows.Handle, n *uint32, o *windows.Overlapped) error {
		return windows.ReadFile(h, b, n, o)
	})
	err = os.NewSyscallError("read", err)
	if err == nil && n == 0 && len(b) > 0 {
		err = io.EOF
	}
	return int(n), err
}

func (f *overlappedFile) Write(b []byte) (int, error) {
	n, err := f.asyncIo(func(h windows.Handle, n *uint32, o *windows.Overlapped) error {
		return windows.WriteFile(h, b, n, o)
	})
	return int(n), os.NewSyscallError("write", err)
}

func (f *overlappedFile) Close() error {
	f.m.Lock()
	defer f.m.Unlock()

	if f.closed {
		return nil
	}
	f.closed = true

	var firstErr error
	if f.h != 0 {
		if err := windows.Close(f.h); err != nil {
			firstErr = err
		}
		f.h = 0
	}

	for _, h := range f.e {
		if err := windows.Close(h); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	f.e = nil
	return firstErr
}

func newOverlappedFile(h windows.Handle) *overlappedFile {
	return &overlappedFile{h: h}
}
