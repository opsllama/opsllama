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
	"os"

	"golang.org/x/sys/unix"
)

// openLogFileNoFollow opens path for appending, creating it if necessary, with
// O_NOFOLLOW so that the open fails atomically if the final path component is a
// symlink. This closes the TOCTOU window inherent in an Lstat-then-open check.
// O_NONBLOCK prevents blocking if the path is a FIFO, and O_CLOEXEC avoids
// leaking the fd across exec.
func openLogFileNoFollow(path string) (*os.File, error) {
	fd, err := unix.Open(
		path,
		unix.O_WRONLY|unix.O_CREAT|unix.O_APPEND|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC,
		0o600,
	)
	if err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(fd), path), nil
}
