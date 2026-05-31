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

//go:build !unix

package telemetry

import "io"

// openLogFileWriter appends cfg.LogFile to base when set. Returns the combined writer,
// an updated cleanup func, and any non-fatal open/chmod errors for logging.
func openLogFileWriter(cfg Config, base io.Writer, cleanup func()) (io.Writer, func(), error, error) {
	return openLogFileWriterFallback(cfg, base, cleanup)
}
