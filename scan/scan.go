package scan

import (
	"os"

	"github.com/shirou/gopsutil/v4/disk"
	"github.com/shirou/gopsutil/v4/mem"
	"github.com/shirou/gopsutil/v4/process"
)

type StorageInfo struct {
	Device      string  `json:"device"`
	Mountpoint  string  `json:"mountpoint"`
	Filesystem  string  `json:"filesystem"`
	Total       uint64  `json:"total"`
	Used        uint64  `json:"used"`
	Free        uint64  `json:"free"`
	UsedPercent float64 `json:"used_percent"`
}

type MemoryInfo struct {
	Total       uint64  `json:"total"`
	Used        uint64  `json:"used"`
	Available   uint64  `json:"available"`
	UsedPercent float64 `json:"used_percent"`
	ProcessRSS  uint64  `json:"process_rss"`
}

// GetMemoryInfo returns system memory usage and this application's resident memory.
func GetMemoryInfo() (MemoryInfo, error) {
	usage, err := mem.VirtualMemory()
	if err != nil {
		return MemoryInfo{}, err
	}
	currentProcess, err := process.NewProcess(int32(os.Getpid()))
	if err != nil {
		return MemoryInfo{}, err
	}
	processMemory, err := currentProcess.MemoryInfo()
	if err != nil {
		return MemoryInfo{}, err
	}
	return MemoryInfo{
		Total:       usage.Total,
		Used:        usage.Used,
		Available:   usage.Available,
		UsedPercent: usage.UsedPercent,
		ProcessRSS:  processMemory.RSS,
	}, nil
}

// GetStorageInfo returns storage information.
func GetStorageInfo() ([]StorageInfo, error) {
	partitions, err := disk.Partitions(false)
	if err != nil {
		return nil, err
	}

	var result []StorageInfo

	for _, p := range partitions {
		usage, err := disk.Usage(p.Mountpoint)
		if err != nil {
			continue
		}

		result = append(result, StorageInfo{
			Device:      p.Device,
			Mountpoint:  p.Mountpoint,
			Filesystem:  p.Fstype,
			Total:       usage.Total,
			Used:        usage.Used,
			Free:        usage.Free,
			UsedPercent: usage.UsedPercent,
		})
	}

	return result, nil
}
