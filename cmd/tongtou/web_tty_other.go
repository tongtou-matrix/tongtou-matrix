//go:build !darwin && !linux && !windows

package main

import "os"

func interactiveTerminal(*os.File) bool { return false }

func privatePairPipe(int) bool { return false }
