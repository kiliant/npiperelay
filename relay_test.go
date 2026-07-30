package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"sync"
	"testing"
	"time"
)

type functionConn struct {
	read  func([]byte) (int, error)
	write func([]byte) (int, error)
}

func (c *functionConn) Read(buf []byte) (int, error) {
	return c.read(buf)
}

func (c *functionConn) Write(buf []byte) (int, error) {
	return c.write(buf)
}

type trackingWriteCloser struct {
	bytes.Buffer
	closed chan struct{}
	once   sync.Once
}

func newTrackingWriteCloser() *trackingWriteCloser {
	return &trackingWriteCloser{closed: make(chan struct{})}
}

func (w *trackingWriteCloser) Close() error {
	w.once.Do(func() { close(w.closed) })
	return nil
}

func waitRelay(t *testing.T, result <-chan error) error {
	t.Helper()
	select {
	case err := <-result:
		return err
	case <-time.After(time.Second):
		t.Fatal("relay did not finish")
		return nil
	}
}

func TestRelayCloseOnPipeEOFTerminatesWithActiveStdin(t *testing.T) {
	stdinReader, stdinWriter := io.Pipe()
	defer stdinWriter.Close()

	conn := &functionConn{
		read: func([]byte) (int, error) {
			return 0, io.EOF
		},
		write: func(buf []byte) (int, error) {
			return len(buf), nil
		},
	}
	stdout := newTrackingWriteCloser()
	result := make(chan error, 1)
	go func() {
		result <- relay(context.Background(), conn, stdinReader, stdout, relayOptions{
			closeOnEOF: true,
		})
	}()

	if err := waitRelay(t, result); err != nil {
		t.Fatalf("relay() error = %v", err)
	}
}

func TestRelayWaitsForStdinAfterPipeEOF(t *testing.T) {
	stdinReader, stdinWriter := io.Pipe()
	monitorRelease := make(chan struct{})
	defer close(monitorRelease)

	var (
		readMu    sync.Mutex
		readCount int
	)
	physicalClose := errors.New("physical pipe close")
	conn := &functionConn{
		read: func([]byte) (int, error) {
			readMu.Lock()
			readCount++
			call := readCount
			readMu.Unlock()
			if call == 1 {
				return 0, io.EOF
			}
			<-monitorRelease
			return 0, physicalClose
		},
		write: func(buf []byte) (int, error) {
			return len(buf), nil
		},
	}
	stdout := newTrackingWriteCloser()
	result := make(chan error, 1)
	go func() {
		result <- relay(context.Background(), conn, stdinReader, stdout, relayOptions{
			isConnectionClosed: func(err error) bool {
				return errors.Is(err, physicalClose)
			},
		})
	}()

	select {
	case <-stdout.closed:
	case <-time.After(time.Second):
		t.Fatal("stdout was not closed after pipe EOF")
	}

	select {
	case err := <-result:
		t.Fatalf("relay returned before stdin EOF: %v", err)
	case <-time.After(20 * time.Millisecond):
	}

	if err := stdinWriter.Close(); err != nil {
		t.Fatalf("close stdin writer: %v", err)
	}
	if err := waitRelay(t, result); err != nil {
		t.Fatalf("relay() error = %v", err)
	}
}

func TestRelayReportsEOFMarkerWriteFailure(t *testing.T) {
	outputRelease := make(chan struct{})
	defer close(outputRelease)

	wantErr := errors.New("write failed")
	conn := &functionConn{
		read: func([]byte) (int, error) {
			<-outputRelease
			return 0, io.EOF
		},
		write: func([]byte) (int, error) {
			return 0, wantErr
		},
	}
	result := make(chan error, 1)
	go func() {
		result <- relay(context.Background(), conn, bytes.NewReader(nil), newTrackingWriteCloser(), relayOptions{
			closeWrite: true,
		})
	}()

	err := waitRelay(t, result)
	if !errors.Is(err, wantErr) {
		t.Fatalf("relay() error = %v, want wrapped %v", err, wantErr)
	}
}

func TestMonitorPipeUsesNonzeroReads(t *testing.T) {
	wantErr := errors.New("closed")
	conn := &functionConn{
		read: func(buf []byte) (int, error) {
			if len(buf) == 0 {
				t.Fatal("monitorPipe used a zero-byte read")
			}
			return 0, wantErr
		},
		write: func(buf []byte) (int, error) {
			return len(buf), nil
		},
	}

	if err := monitorPipe(conn); !errors.Is(err, wantErr) {
		t.Fatalf("monitorPipe() error = %v, want %v", err, wantErr)
	}
}
