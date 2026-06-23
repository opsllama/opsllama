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

package telemetry

import (
	"errors"
	"io"
	"os"

	"golang.org/x/sys/unix"
)

// openLogFileWriter appends cfg.LogFile to base when set. Returns the combined writer,
// an updated cleanup func, and any non-fatal open/chmod errors for logging.
func openLogFileWriter(cfg Config, base io.Writer, cleanup func()) (io.Writer, func(), error, error) {
	if cfg.LogFile == "" {
		return base, cleanup, nil, nil
	}

	// Open the file atomically:
	// - O_NOFOLLOW avoids symlink swap TOCTOU attacks.
	// - O_NONBLOCK prevents indefinite hanging if the path points to a FIFO.
	// - O_CLOEXEC prevents fd leaks to child processes.
	fd, err := unix.Open(cfg.LogFile, unix.O_WRONLY|unix.O_CREAT|unix.O_APPEND|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0o600)
	if err != nil {
		if errors.Is(err, unix.ELOOP) {
			return base, cleanup, errors.New("log file path is a symlink; use a regular file path"), nil
		}
		return base, cleanup, err, nil
	}

	f := osNewFile(uintptr(fd), cfg.LogFile)
	if f == nil {
		// Safe to discard Close error because we failed to wrap the fd in os.NewFile and are returning an error.
		_ = unix.Close(fd)
		return base, cleanup, errors.New("log file path: invalid file descriptor"), nil
	}

	// Post-open defense-in-depth: assert that the file descriptor is a regular file
	fi, err := fileStat(f)
	if err != nil {
		// Safe to discard Close error because we are already returning the stat error.
		_ = f.Close()
		return base, cleanup, err, nil
	}
	if !fi.Mode().IsRegular() {
		// Safe to discard Close error because the path is not a regular file and we are returning an error.
		_ = f.Close()
		return base, cleanup, errors.New("log file path is not a regular file"), nil
	}

	// Clear O_NONBLOCK so that subsequent log writes are blocking
	if err := setNonblock(fd, false); err != nil {
		// Safe to discard Close error because we failed to disable non-blocking mode and are returning an error.
		_ = f.Close()
		return base, cleanup, err, nil
	}

	if chmodErr := chmodFile(f, 0o600); chmodErr != nil {
		// Safe to discard Close error because we are returning the chmod initialization error.
		_ = f.Close()
		return base, cleanup, nil, chmodErr
	}
	newCleanup := func() {
		cleanup()
		// Safe to discard Close error on log file cleanup during application shutdown.
		_ = f.Close()
	}
	return io.MultiWriter(base, f), newCleanup, nil, nil
}

// Package-level hooks for testing defensive error paths.
var (
	osNewFile = os.NewFile
	fileStat  = func(f *os.File) (os.FileInfo, error) {
		return f.Stat()
	}
)
var setNonblock = unix.SetNonblock
