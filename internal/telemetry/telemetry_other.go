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

//go:build !unix && !windows

package telemetry

import (
	"fmt"
	"io"
	"os"
)

// openLogFileWriter appends cfg.LogFile to base when set. Returns the combined writer,
// an updated cleanup func, and any non-fatal open/chmod errors for logging.
func openLogFileWriter(cfg Config, base io.Writer, cleanup func()) (io.Writer, func(), error, error) {
	if cfg.LogFile == "" {
		return base, cleanup, nil, nil
	}
	var fileOpenErr error
	if fi, err := os.Lstat(cfg.LogFile); err == nil {
		if fi.Mode()&os.ModeSymlink != 0 {
			fileOpenErr = fmt.Errorf("log file path is a symlink; use a regular file path")
		} else if !fi.Mode().IsRegular() {
			fileOpenErr = fmt.Errorf("log file path is not a regular file")
		}
	}
	if fileOpenErr != nil {
		return base, cleanup, fileOpenErr, nil
	}
	f, err := os.OpenFile(cfg.LogFile, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600) //nolint:gosec // G304: user-configured path, pre-validated if the file exists
	if err != nil {
		return base, cleanup, err, nil
	}
	if chmodErr := chmodFile(f, 0o600); chmodErr != nil {
		_ = f.Close()
		return base, cleanup, nil, chmodErr
	}
	newCleanup := func() {
		cleanup()
		_ = f.Close()
	}
	return io.MultiWriter(base, f), newCleanup, nil, nil
}
