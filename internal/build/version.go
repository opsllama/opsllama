// Package build holds build-time metadata injected via -ldflags.
package build

// Version is set at build time via -ldflags "-X github.com/.../build.Version=v1.2.3".
var Version = "dev"
