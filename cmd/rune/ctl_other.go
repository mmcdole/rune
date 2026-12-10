//go:build !unix

package main

func ignoreSIGPIPE() {}

func isBrokenPipe(err error) bool {
	return false
}
