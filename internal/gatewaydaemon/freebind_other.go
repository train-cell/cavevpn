//go:build !linux

package gatewaydaemon

import "syscall"

func freebind(string, string, syscall.RawConn) error { return nil }
