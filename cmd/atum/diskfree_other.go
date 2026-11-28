//go:build !unix

package main

// freeBytes is not implemented on this platform; the disk check is skipped.
func freeBytes(string) (uint64, bool) { return 0, false }
