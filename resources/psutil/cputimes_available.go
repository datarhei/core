//go:build !darwin || cgo

package psutil

// cpuTimesAvailable is whether the CPU times of the system can be read on this platform.
const cpuTimesAvailable = true
