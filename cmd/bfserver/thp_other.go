//go:build !linux

package main

// disableHugePages: transparent huge pages are a Linux matter (thp_linux.go).
func disableHugePages() error { return nil }
