// Copyright 2026 Thiago Gonzaga
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

//go:build unix

package config

import (
	"errors"
	"fmt"
	"os"

	"golang.org/x/sys/unix"
)

// Package-level hooks for testing defensive error paths.
var (
	osNewFile = os.NewFile
	fileStat  = func(f *os.File) (os.FileInfo, error) {
		return f.Stat()
	}
)
var setNonblock = unix.SetNonblock

func loadSecretsFile(path string) (map[string]string, error) {
	// Open the file atomically:
	// - O_NOFOLLOW avoids symlink swap TOCTOU attacks.
	// - O_NONBLOCK prevents indefinite hanging if the path points to a FIFO.
	// - O_CLOEXEC prevents fd leaks to child processes.
	fd, err := unix.Open(path, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		if errors.Is(err, unix.ELOOP) {
			return nil, errors.New("secrets file path is a symlink; use a regular file path")
		}
		return nil, err
	}

	f := osNewFile(uintptr(fd), path)
	if f == nil {
		// Safe to discard Close error because we failed to wrap the fd in os.NewFile and are returning an error.
		_ = unix.Close(fd)
		return nil, errors.New("secrets file path: invalid file descriptor")
	}
	// Safe to discard Close error on read-only file handle.
	defer func() { _ = f.Close() }()

	// Post-open defense-in-depth: assert that the file descriptor is a regular file
	fi, err := fileStat(f)
	if err != nil {
		return nil, err
	}
	if !fi.Mode().IsRegular() {
		return nil, errors.New("secrets file path is not a regular file")
	}

	// Validate exact 0600 permissions
	if fi.Mode().Perm() != 0o600 {
		return nil, fmt.Errorf("secrets file must have 0600 permissions (got %04o)", fi.Mode().Perm())
	}

	// Clear O_NONBLOCK so that reading is blocking
	if err := setNonblock(fd, false); err != nil {
		return nil, err
	}

	return parseSecrets(f)
}
