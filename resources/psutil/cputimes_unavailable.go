//go:build darwin && !cgo

package psutil

// cpuTimesAvailable is whether the CPU times of the system can be read on this platform. On macOS,
// gopsutil can only read them with cgo, see cpu_darwin_nocgo.go of gopsutil.
const cpuTimesAvailable = false
