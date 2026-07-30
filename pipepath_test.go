package main

import "testing"

func TestNormalizePipePath(t *testing.T) {
	tests := []struct {
		name string
		path string
		want string
	}{
		{
			name: "forward slashes",
			path: `//./pipe/docker_engine`,
			want: `//./pipe/docker_engine`,
		},
		{
			name: "backslashes and case insensitive namespace",
			path: `\\.\PIPE\openssh-ssh-agent`,
			want: `//./pipe/openssh-ssh-agent`,
		},
		{
			name: "dots within a valid name",
			path: `//./pipe/service..v2`,
			want: `//./pipe/service..v2`,
		},
		{
			name: "nested pipe name",
			path: `//./pipe/service/instance`,
			want: `//./pipe/service/instance`,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := normalizePipePath(tt.path)
			if err != nil {
				t.Fatalf("normalizePipePath() error = %v", err)
			}
			if got != tt.want {
				t.Fatalf("normalizePipePath() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestNormalizePipePathRejectsInvalidPaths(t *testing.T) {
	paths := []string{
		``,
		`//./pipe/`,
		`//server/pipe/name`,
		`//./pipe/../name`,
		"//./pipe/name\x00suffix",
	}

	for _, path := range paths {
		t.Run(path, func(t *testing.T) {
			if _, err := normalizePipePath(path); err == nil {
				t.Fatalf("normalizePipePath(%q) unexpectedly succeeded", path)
			}
		})
	}
}
