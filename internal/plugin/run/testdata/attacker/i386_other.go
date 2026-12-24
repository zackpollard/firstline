//go:build !amd64

package main

func i386(uintptr) uintptr { return 0 }
