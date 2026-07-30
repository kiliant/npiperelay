package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
)

type relayOptions struct {
	closeWrite         bool
	closeOnEOF         bool
	closeOnStdinEOF    bool
	verbose            bool
	isConnectionClosed func(error) bool
}

func (o relayOptions) connectionClosed(err error) bool {
	return err != nil && o.isConnectionClosed != nil && o.isConnectionClosed(err)
}

// relay copies data in both directions until both logical streams finish, one
// of the requested early-termination conditions is met, or the pipe closes.
// The caller owns conn and must close it after relay returns to interrupt any
// operation that is still pending in a background goroutine.
func relay(ctx context.Context, conn io.ReadWriter, stdin io.Reader, stdout io.WriteCloser, opts relayOptions) error {
	stdinResult := make(chan error, 1)
	pipeResult := make(chan error, 1)

	go func() {
		_, err := io.Copy(conn, stdin)
		stdinResult <- err
	}()

	go func() {
		_, err := io.Copy(stdout, conn)
		pipeResult <- err
	}()

	var (
		pipeEOF       bool
		monitorResult <-chan error
	)

	for {
		select {
		case <-ctx.Done():
			return nil

		case err := <-stdinResult:
			stdinResult = nil
			if err != nil {
				if opts.connectionClosed(err) {
					return nil
				}
				return fmt.Errorf("copy from stdin to pipe failed: %w", err)
			}

			if opts.verbose {
				log.Println("copy from stdin to pipe finished")
			}

			if opts.closeOnStdinEOF {
				return nil
			}

			if opts.closeWrite {
				if _, err := conn.Write(nil); err != nil {
					if opts.connectionClosed(err) {
						return nil
					}
					return fmt.Errorf("send EOF marker to pipe failed: %w", err)
				}
			}

			// The output direction already reached its logical EOF, so there
			// is no remaining work once stdin has also finished.
			if pipeEOF {
				return nil
			}

		case err := <-pipeResult:
			pipeResult = nil
			if opts.connectionClosed(err) {
				if opts.verbose {
					log.Println("copy from pipe to stdout finished: pipe closed")
				}
				return nil
			}
			if err != nil {
				return fmt.Errorf("copy from pipe to stdout failed: %w", err)
			}

			if opts.verbose {
				log.Println("copy from pipe to stdout finished")
			}

			pipeEOF = true
			if opts.closeOnEOF {
				return nil
			}

			if err := stdout.Close(); err != nil {
				return fmt.Errorf("close stdout failed: %w", err)
			}

			// With no input left to forward, both logical directions are done.
			if stdinResult == nil {
				return nil
			}

			// Keep detecting a physical pipe closure while stdin may still
			// produce data. Use a real buffer so this does not become a busy
			// loop of zero-byte reads.
			monitor := make(chan error, 1)
			monitorResult = monitor
			go func() {
				monitor <- monitorPipe(conn)
			}()

		case err := <-monitorResult:
			monitorResult = nil
			if errors.Is(err, io.EOF) || opts.connectionClosed(err) {
				if opts.verbose {
					log.Println("pipe closed")
				}
				return nil
			}
			if err != nil {
				return fmt.Errorf("pipe error: %w", err)
			}
		}
	}
}

func monitorPipe(conn io.Reader) error {
	buf := make([]byte, 32*1024)
	for {
		_, err := conn.Read(buf)
		if err != nil {
			return err
		}
	}
}
