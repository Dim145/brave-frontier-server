//go:build linux

package main

import "syscall"

// Transparent huge pages (BF_HUGE_PAGES, docs/operations.md § "Memory: transparent huge
// pages"). On a host that has them on "always" with the kernel's default khugepaged settings,
// the kernel gathers into huge pages again the memory the Go runtime gave back after a burst
// (startup, a validation of the client tables): the process then holds hundreds of megabytes
// that nothing uses. Measured on 2026-12-23, three minutes after such a burst, for the same
// 205 MiB of live heap: 446 MiB resident with huge pages, 325 MiB without.
//
// The runtime has a switch for its heap (GODEBUG=disablethp=1), which its documentation says
// will be removed; the kernel's own switch covers the whole process and stays.

// prSetTHPDisable is PR_SET_THP_DISABLE (linux/prctl.h).
const prSetTHPDisable = 41

// disableHugePages asks the kernel not to back the memory of this process with transparent
// huge pages, from now on. The huge pages it already has stay until they are given back.
func disableHugePages() error {
	if _, _, errno := syscall.Syscall6(syscall.SYS_PRCTL, prSetTHPDisable, 1, 0, 0, 0, 0); errno != 0 {
		return errno
	}
	return nil
}
