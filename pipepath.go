package main

import (
	"fmt"
	"strings"
)

// localPipePrefix is the canonical spelling accepted by the Windows APIs after
// normalizePipePath converts backslashes to forward slashes.
const localPipePrefix = `//./pipe/`

// normalizePipePath validates a local Windows named-pipe path and returns it in
// //./pipe/name form. Remote pipe paths and parent-directory components are
// intentionally rejected.
func normalizePipePath(path string) (string, error) {
	if strings.ContainsRune(path, '\x00') {
		return "", fmt.Errorf("invalid pipe path: contains null byte")
	}

	normalized := strings.ReplaceAll(path, `\`, `/`)
	if len(normalized) < len(localPipePrefix) ||
		!strings.EqualFold(normalized[:len(localPipePrefix)], localPipePrefix) {
		return "", fmt.Errorf("invalid pipe path: must start with //./pipe/")
	}

	name := normalized[len(localPipePrefix):]
	if name == "" {
		return "", fmt.Errorf("invalid pipe path: pipe name is empty")
	}
	for _, component := range strings.Split(name, "/") {
		if component == ".." {
			return "", fmt.Errorf("invalid pipe path: contains path traversal")
		}
	}

	// Canonicalize the namespace portion while preserving the pipe name.
	return localPipePrefix + name, nil
}
