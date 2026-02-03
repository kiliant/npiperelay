package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"golang.org/x/sys/windows"
)

const cERROR_PIPE_NOT_CONNECTED syscall.Errno = 233

var (
	poll            = flag.Bool("p", false, "poll until the named pipe exists")
	closeWrite      = flag.Bool("s", false, "send a 0-byte message to the pipe after EOF on stdin")
	closeOnEOF      = flag.Bool("ep", false, "terminate on EOF reading from the pipe, even if there is more data to write")
	closeOnStdinEOF = flag.Bool("ei", false, "terminate on EOF reading from stdin, even if there is more data to write")
	verbose         = flag.Bool("v", false, "verbose output on stderr")
)

func validatePipePath(p string) error {
	// Normalize path separators
	p = filepath.ToSlash(p)

	// Check for valid pipe path pattern on normalized path
	if !strings.HasPrefix(p, `//./pipe/`) {
		return fmt.Errorf("invalid pipe path: must start with //./pipe/")
	}

	// Check for path traversal attempts
	if strings.Contains(p, "..") {
		return fmt.Errorf("invalid pipe path: contains path traversal")
	}

	// Check for null bytes
	if strings.Contains(p, "\x00") {
		return fmt.Errorf("invalid pipe path: contains null byte")
	}

	return nil
}

func dialPipe(p string, poll bool) (*overlappedFile, error) {
	if err := validatePipePath(p); err != nil {
		return nil, err
	}

	p16, err := windows.UTF16FromString(p)
	if err != nil {
		return nil, err
	}
	for {
		h, err := windows.CreateFile(&p16[0], windows.GENERIC_READ|windows.GENERIC_WRITE, 0, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_OVERLAPPED, 0)
		if err == nil {
			return newOverlappedFile(h), nil
		}
		if poll && os.IsNotExist(err) {
			time.Sleep(200 * time.Millisecond)
			continue
		}
		return nil, &os.PathError{Path: p, Op: "open", Err: err}
	}
}

func underlyingError(err error) error {
	if serr, ok := err.(*os.SyscallError); ok {
		return serr.Err
	}
	var pathErr *os.PathError
	if errors.As(err, &pathErr) {
		return pathErr.Err
	}
	return err
}

func main() {
	flag.Parse()
	args := flag.Args()
	if len(args) != 1 {
		flag.Usage()
		os.Exit(1)
	}

	// Setup context with cancellation
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// Handle signals for graceful shutdown
	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)
	go func() {
		<-sigCh
		if *verbose {
			log.Println("received interrupt signal, shutting down")
		}
		cancel()
	}()

	if *verbose {
		log.Println("connecting to", args[0])
	}

	conn, err := dialPipe(args[0], *poll)
	if err != nil {
		log.Fatalln(err)
	}
	defer conn.Close()

	if *verbose {
		log.Println("connected")
	}

	var wg sync.WaitGroup
	errCh := make(chan error, 2)

	// Copy from stdin to pipe
	wg.Add(1)
	go func() {
		defer wg.Done()
		_, err := io.Copy(conn, os.Stdin)
		if err != nil && ctx.Err() == nil {
			errCh <- fmt.Errorf("copy from stdin to pipe failed: %w", err)
			cancel()
			return
		}

		if *verbose {
			log.Println("copy from stdin to pipe finished")
		}

		if *closeOnStdinEOF {
			cancel()
			return
		}

		if *closeWrite {
			// A zero-byte write on a message pipe indicates that no more data is coming
			conn.Write(nil)
		}
		os.Stdin.Close()
	}()

	// Copy from pipe to stdout
	wg.Add(1)
	go func() {
		defer wg.Done()
		_, err := io.Copy(os.Stdout, conn)

		if underlyingError(err) == windows.ERROR_BROKEN_PIPE ||
			underlyingError(err) == cERROR_PIPE_NOT_CONNECTED {
			if *verbose {
				log.Println("copy from pipe to stdout finished: pipe closed")
			}
			cancel()
			return
		}

		if err != nil && ctx.Err() == nil {
			errCh <- fmt.Errorf("copy from pipe to stdout failed: %w", err)
			cancel()
			return
		}

		if *verbose {
			log.Println("copy from pipe to stdout finished")
		}

		if !*closeOnEOF {
			os.Stdout.Close()

			// Keep reading until we get ERROR_BROKEN_PIPE or context is cancelled
			for {
				select {
				case <-ctx.Done():
					return
				default:
				}

				_, err := conn.Read(nil)
				if underlyingError(err) == windows.ERROR_BROKEN_PIPE {
					if *verbose {
						log.Println("pipe closed")
					}
					cancel()
					return
				} else if err != nil {
					errCh <- fmt.Errorf("pipe error: %w", err)
					cancel()
					return
				}
			}
		}
	}()

	// Wait for completion
	done := make(chan struct{})
	go func() {
		wg.Wait()
		close(done)
	}()

	for {
		select {
		case <-done:
			// Normal completion; check for any pending error
			select {
			case err := <-errCh:
				log.Fatalln(err)
			default:
			}
			return
		case err := <-errCh:
			log.Fatalln(err)
		case <-ctx.Done():
			// Context cancelled; check if an error was reported
			select {
			case err := <-errCh:
				log.Fatalln(err)
			default:
			}
			return
		}
	}
}
