//go:build unix

package main

import (
	"net"
	"os"
)

func dial() (net.Conn, error) {
	path := os.Getenv("CAVEVPN_AGENT_SOCKET")
	if path == "" {
		path = "/run/cavevpn/agent.sock"
	}
	return net.Dial("unix", path)
}
