package main

// Keep OS calls at the edge so other hosts can exercise the handle checks.
func winConsole(handle uintptr, mode func(uintptr, *uint32) error) bool {
	var value uint32
	return handle != 0 && handle != ^uintptr(0) && mode(handle, &value) == nil
}

func winPairPipe(fd int, fileType func(uintptr) (uint32, error), pipe uint32) bool {
	if fd < 3 {
		return false
	}
	kind, err := fileType(uintptr(fd))
	return err == nil && kind == pipe
}
