//go:build linux

package main

import (
	"errors"
	"os"
	"regexp"
	"syscall"
	"testing"
)

// TestDisableHugePages checks that the kernel takes the request: /proc/self/status then says
// that transparent huge pages are off for the process.
func TestDisableHugePages(t *testing.T) {
	if err := disableHugePages(); err != nil {
		if errors.Is(err, syscall.EINVAL) {
			t.Skip("a kernel without transparent huge pages")
		}
		t.Fatal(err)
	}
	status, err := os.ReadFile("/proc/self/status")
	if err != nil {
		t.Skip(err)
	}
	m := regexp.MustCompile(`(?m)^THP_enabled:\s*(\d)`).FindSubmatch(status)
	if m == nil {
		t.Skip("a kernel that does not report THP_enabled")
	}
	if string(m[1]) != "0" {
		t.Fatalf("THP_enabled: %s after the request", m[1])
	}
}
