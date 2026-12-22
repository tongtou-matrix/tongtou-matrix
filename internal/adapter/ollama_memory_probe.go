package adapter

// MEMORYSTATUSEX uses two DWORDs followed by seven DWORDLONGs.
type winMemoryStatus struct {
	Length, Load                                       uint32
	TotalPhys, AvailPhys, TotalPageFile, AvailPageFile uint64
	TotalVirtual, AvailVirtual, AvailExtendedVirtual   uint64
}

func winPhysicalMemory(query func(*winMemoryStatus) bool) uint64 {
	status := winMemoryStatus{Length: 64}
	if !query(&status) {
		return 0
	}
	return status.TotalPhys
}
