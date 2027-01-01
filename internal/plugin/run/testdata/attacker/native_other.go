//go:build !linux

package main

func native(string)        {}
func grab(string)          {}
func crash(string, string) {}
