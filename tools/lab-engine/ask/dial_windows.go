package main

import (
	"context"
	"net"
	"time"

	"github.com/train-cell/cavevpn/internal/platform/windows"
)

func dial() (net.Conn, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return windows.Dial(ctx)
}
