package speed

import (
	"unsafe"

	"golang.org/x/sys/windows"
)

// tcpInfo is TCP_INFO_v0 of mstcpip.h. Windows 10 has it since version 1703.
type tcpInfo struct {
	State             int32
	Mss               uint32
	ConnectionTimeMs  uint64
	TimestampsEnabled uint8
	RttUs             uint32
	MinRttUs          uint32
	BytesInFlight     uint32
	Cwnd              uint32
	SndWnd            uint32
	RcvWnd            uint32
	RcvBuf            uint32
	BytesOut          uint64
	BytesIn           uint64
	BytesReordered    uint32
	BytesRetrans      uint32
	FastRetrans       uint32
	DupAcksIn         uint32
	TimeoutEpisodes   uint32
	SynRetrans        uint8
}

const sioTCPInfo = 0xD8000027

func infoOf(fd uintptr) (i tcpInfo, err error) {
	var version, size uint32
	err = windows.WSAIoctl(windows.Handle(fd), sioTCPInfo, (*byte)(unsafe.Pointer(&version)), uint32(unsafe.Sizeof(version)),
		(*byte)(unsafe.Pointer(&i)), uint32(unsafe.Sizeof(i)), &size, nil, 0)
	return i, err
}

// queued is what the other side has not confirmed yet. Windows does not say how
// much is waiting, but how much it has sent, so the rest is what waits.
func queued(fd uintptr, written int64) int64 {
	i, err := infoOf(fd)
	if err != nil {
		return 0
	}
	return written - (int64(i.BytesOut) - int64(i.BytesRetrans) - int64(i.BytesInFlight))
}
