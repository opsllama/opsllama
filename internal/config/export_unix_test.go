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

import "os"

// ExportMockSecretsUnix exports the unix-specific hooks for testing.
func ExportMockSecretsUnix(
	newFile func(fd uintptr, name string) *os.File,
	stat func(f *os.File) (os.FileInfo, error),
	setNonblockHook func(fd int, nonblocking bool) error,
) func() {
	origNewFile := osNewFile
	origStat := fileStat
	origSetNonblock := setNonblock

	osNewFile = newFile
	fileStat = stat
	setNonblock = setNonblockHook

	return func() {
		osNewFile = origNewFile
		fileStat = origStat
		setNonblock = origSetNonblock
	}
}
