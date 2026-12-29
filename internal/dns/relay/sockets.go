package relay

import (
	"errors"
	"net"
	"net/netip"
	"os"
	"strconv"
	"sync"
)

// ErrPortInUse means another program already answers DNS on the address.
var ErrPortInUse = errors.New("the DNS port is in use")

// Sockets are bound by the agent, which may use port 53, and read by the relay,
// which may not. The agent keeps its copies, so the port stays taken when the
// relay ends and nobody else can start answering in its place.
type Sockets struct {
	Addrs []netip.AddrPort
	mu    sync.Mutex
	udp   []*net.UDPConn
	tcp   []*net.TCPListener
}

// Bind takes UDP and TCP on every address. The first address is required. The
// others are left out when this computer does not have them, for example without
// IPv6, or when another DNS program answers there. Whoever tells the system
// where to ask must use Addrs and nothing else: questions to an address that is
// left out would go around the filters.
//
// Port 0 takes any port that is free for both. The system chooses it for UDP
// alone, so TCP may have to try again with another one.
func Bind(port uint16, addrs ...netip.Addr) (s *Sockets, err error) {
	for range 20 {
		if s, err = bind(port, addrs); port != 0 || err != ErrPortInUse {
			break
		}
	}
	return s, err
}

func bind(port uint16, addrs []netip.Addr) (*Sockets, error) {
	s := &Sockets{}
	for i, a := range addrs {
		if !a.IsLoopback() {
			s.Close()
			return nil, errors.New("the relay listens on this computer only")
		}
		ap := netip.AddrPortFrom(a, port)
		u, err := net.ListenUDP("udp", net.UDPAddrFromAddrPort(ap))
		if err == nil && port == 0 {
			ap = u.LocalAddr().(*net.UDPAddr).AddrPort()
			port = ap.Port()
		}
		var t *net.TCPListener
		if err == nil {
			if t, err = net.ListenTCP("tcp", net.TCPAddrFromAddrPort(ap)); err != nil {
				u.Close()
			}
		}
		switch {
		case err == nil:
			s.Addrs, s.udp, s.tcp = append(s.Addrs, ap), append(s.udp, u), append(s.tcp, t)
		case i > 0:
		case inUse(err):
			return nil, ErrPortInUse
		default:
			return nil, err
		}
	}
	return s, nil
}

// Close gives the port back.
func (s *Sockets) Close() {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, c := range s.udp {
		c.Close()
	}
	for _, c := range s.tcp {
		c.Close()
	}
	s.udp, s.tcp = nil, nil
}

// inherit duplicates the sockets for a child process.
func (s *Sockets) inherit() (args []string, files []*os.File, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	add := func(kind string, f *os.File, err error) error {
		if err != nil {
			return err
		}
		args = append(args, kind+"="+strconv.Itoa(3+len(files)))
		files = append(files, f)
		return nil
	}
	for i := range s.udp {
		f, e := s.udp[i].File()
		err = errors.Join(err, add("udp", f, e))
		f, e = s.tcp[i].File()
		err = errors.Join(err, add("tcp", f, e))
	}
	if err != nil {
		for _, f := range files {
			f.Close()
		}
		return nil, nil, err
	}
	return args, files, nil
}
