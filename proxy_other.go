//go:build !windows

package main

func readWinProxy() (enable uint32, server, override string) { return 0, "", "" }
