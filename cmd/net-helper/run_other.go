//go:build !linux

package main

import "errors"

func run() error { return errors.New("a gateway or exit server needs Linux") }
