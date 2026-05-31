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

//go:build !windows

package telemetry

import (
	"fmt"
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

	// Open the file atomically with O_NOFOLLOW to avoid symlink swap TOCTOU attacks
	fd, err := unix.Open(cfg.LogFile, unix.O_WRONLY|unix.O_CREAT|unix.O_APPEND|unix.O_NOFOLLOW, 0o600)
	if err != nil {
		return base, cleanup, err, nil
	}

	f := os.NewFile(uintptr(fd), cfg.LogFile)

	// Post-open defense-in-depth: assert that the file descriptor is a regular file
	fi, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return base, cleanup, err, nil
	}
	if !fi.Mode().IsRegular() {
		_ = f.Close()
		return base, cleanup, fmt.Errorf("log file path is not a regular file"), nil
	}

	chmodErr := f.Chmod(0o600)
	newCleanup := func() {
		cleanup()
		_ = f.Close()
	}
	return io.MultiWriter(base, f), newCleanup, nil, chmodErr
}
