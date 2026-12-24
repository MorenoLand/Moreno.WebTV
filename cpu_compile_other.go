//go:build !amd64

package main

func (c *CPU) runCompiled(uint64) uint64 { return 0 }
