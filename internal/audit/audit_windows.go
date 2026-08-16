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

//go:build windows

package audit

import (
	"fmt"
	"os"
	"syscall"
)

// fileReadAttributes is the FILE_READ_ATTRIBUTES access right (0x0080).
//
// The standard library's syscall package does not export a
// FILE_READ_ATTRIBUTES constant, so it is defined here from its documented
// Win32 value. Referencing syscall.FILE_READ_ATTRIBUTES does not compile.
const fileReadAttributes = 0x0080

func openAuditFileImpl(path string) (*os.File, error) {
	pathPtr, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return nil, fmt.Errorf("audit: invalid path %q: %w", path, err)
	}

	// Open with append access, plus read-attributes for the metadata check below.
	// Avoid GENERIC_WRITE here because it expands to broader rights such as FILE_WRITE_DATA,
	// which can fail on append-only ACLs.
	access := uint32(syscall.FILE_APPEND_DATA | fileReadAttributes)
	shareMode := uint32(syscall.FILE_SHARE_READ | syscall.FILE_SHARE_WRITE)
	createmode := uint32(syscall.OPEN_ALWAYS)
	// Use FILE_FLAG_OPEN_REPARSE_POINT so we open the reparse point itself instead of following it.
	attrs := uint32(syscall.FILE_ATTRIBUTE_NORMAL | syscall.FILE_FLAG_OPEN_REPARSE_POINT)

	h, err := syscall.CreateFile(pathPtr, access, shareMode, nil, createmode, attrs, 0)
	if err != nil {
		return nil, fmt.Errorf("audit: open file %q: %w", path, err)
	}

	var d syscall.ByHandleFileInformation
	if err := syscall.GetFileInformationByHandle(h, &d); err != nil {
		// Safe to discard CloseHandle error as we are already returning the initialization error.
		_ = syscall.CloseHandle(h)
		return nil, fmt.Errorf("audit: get file info %q: %w", path, err)
	}

	if d.FileAttributes&syscall.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
		// Safe to discard CloseHandle error as we are already returning the initialization error.
		_ = syscall.CloseHandle(h)
		return nil, fmt.Errorf("audit: path %q is a reparse point/symlink", path)
	}

	return os.NewFile(uintptr(h), path), nil
}
