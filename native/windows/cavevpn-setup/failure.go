package main

import (
	"errors"
	"strings"

	"github.com/train-cell/cavevpn/internal/agentapi"
	"github.com/train-cell/cavevpn/internal/platform/local"
	"github.com/train-cell/cavevpn/internal/platform/windows"
)

// failure is what the administrator reads when a command did not finish: a code,
// and what Windows said. Without the second part nobody could help them.
func failure(command, dir string, err error) string {
	code := "INTERNAL"
	var ae *agentapi.Error
	switch {
	case errors.As(err, &ae):
		code = ae.Code
	case errors.Is(err, local.ErrForeign):
		code = "CONFLICT"
	case errors.Is(err, windows.ErrUnprotected):
		return "CONFLICT: somebody who is no administrator can change the folder " + dir +
			" or one above it.\nThe service has every right on this computer, so it is not installed there. " +
			"Correct the permissions of the folder and try again."
	}
	text := code + ": the command " + command + " did not finish"
	cause := err
	if ae != nil && ae.Cause != nil {
		cause = ae.Cause
	}
	return text + "\nThe reason: " + strings.ReplaceAll(cause.Error(), "\n", "\n  ")
}
