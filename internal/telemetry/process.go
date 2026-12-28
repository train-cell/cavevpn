package telemetry

import "runtime/metrics"

// goMemory is what the Go runtime holds. macOS offers the real figure only to
// programs that link its C libraries, and this comes close for a Go program.
func goMemory() uint64 {
	samples := []metrics.Sample{
		{Name: "/memory/classes/total:bytes"},
		{Name: "/memory/classes/heap/released:bytes"},
	}
	metrics.Read(samples)
	total, released := samples[0].Value.Uint64(), samples[1].Value.Uint64()
	return total - min(released, total)
}
