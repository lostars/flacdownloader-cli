//go:build !linux

// Package netenv configures OS-specific networking compatibility.
package netenv

// Init is a no-op on platforms where Go already uses native DNS and root CAs.
func Init() {}
