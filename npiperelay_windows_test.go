//go:build windows

package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"testing"
	"time"

	winio "github.com/Microsoft/go-winio"
)

func TestDialPipePollingHonorsContext(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Millisecond)
	defer cancel()

	path := fmt.Sprintf(`//./pipe/npiperelay-missing-%d-%d`, os.Getpid(), time.Now().UnixNano())
	started := time.Now()
	conn, err := dialPipe(ctx, path, true)
	if conn != nil {
		_ = conn.Close()
		t.Fatal("dialPipe() unexpectedly connected")
	}
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("dialPipe() error = %v, want context deadline exceeded", err)
	}
	if elapsed := time.Since(started); elapsed > time.Second {
		t.Fatalf("dialPipe() took %v to observe cancellation", elapsed)
	}
}

func TestDialPipeTransfersDataAndEOFMarker(t *testing.T) {
	path := fmt.Sprintf(`\\.\pipe\npiperelay-test-%d-%d`, os.Getpid(), time.Now().UnixNano())
	listener, err := winio.ListenPipe(path, &winio.PipeConfig{
		MessageMode:      true,
		InputBufferSize:  4096,
		OutputBufferSize: 4096,
	})
	if err != nil {
		t.Fatalf("ListenPipe() error = %v", err)
	}
	defer listener.Close()

	accepted := make(chan net.Conn, 1)
	acceptErr := make(chan error, 1)
	go func() {
		conn, err := listener.Accept()
		if err != nil {
			acceptErr <- err
			return
		}
		accepted <- conn
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	client, err := dialPipe(ctx, path, true)
	if err != nil {
		t.Fatalf("dialPipe() error = %v", err)
	}
	defer client.Close()

	var server net.Conn
	select {
	case server = <-accepted:
		defer server.Close()
	case err := <-acceptErr:
		t.Fatalf("Accept() error = %v", err)
	case <-ctx.Done():
		t.Fatalf("Accept() timed out: %v", ctx.Err())
	}
	if err := server.SetDeadline(time.Now().Add(time.Second)); err != nil {
		t.Fatalf("SetDeadline() error = %v", err)
	}

	request := []byte("request")
	if _, err := client.Write(request); err != nil {
		t.Fatalf("client.Write() error = %v", err)
	}
	receivedRequest := make([]byte, len(request))
	if _, err := io.ReadFull(server, receivedRequest); err != nil {
		t.Fatalf("server read error = %v", err)
	}
	if string(receivedRequest) != string(request) {
		t.Fatalf("server received %q, want %q", receivedRequest, request)
	}

	response := []byte("response")
	if _, err := server.Write(response); err != nil {
		t.Fatalf("server.Write() error = %v", err)
	}
	receivedResponse := make([]byte, len(response))
	if _, err := io.ReadFull(client, receivedResponse); err != nil {
		t.Fatalf("client read error = %v", err)
	}
	if string(receivedResponse) != string(response) {
		t.Fatalf("client received %q, want %q", receivedResponse, response)
	}

	if _, err := client.Write(nil); err != nil {
		t.Fatalf("write EOF marker error = %v", err)
	}
	if _, err := server.Read(make([]byte, 1)); !errors.Is(err, io.EOF) {
		t.Fatalf("server read after EOF marker = %v, want io.EOF", err)
	}
}
