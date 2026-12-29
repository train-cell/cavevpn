//go:build !darwin

package main

import "errors"

func openCard(string) (frames, error) {
	return nil, errors.New("only macOS has the pair of fake network cards this needs. Use -plain on a computer of its own.")
}
