//go:build !windows

package main

import "errors"

var errState = errors.New("state requires a private 0700 directory outside Git with safe ancestors")

func stateDirFailure(error) error { return errState }
