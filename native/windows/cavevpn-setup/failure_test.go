package main

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/train-cell/cavevpn/internal/agentapi"
	"github.com/train-cell/cavevpn/internal/platform/local"
	"github.com/train-cell/cavevpn/internal/platform/windows"
)

func TestAFailureSaysWhy(t *testing.T) {
	refused := errors.New("The parameter is incorrect.")
	for name, c := range map[string]struct {
		err  error
		want []string
	}{
		"what Windows said":         {errors.Join(refused, errors.New("and the second thing")), []string{"INTERNAL: the command install did not finish", "The parameter is incorrect.", "and the second thing"}},
		"a file is missing":         {&agentapi.Error{Code: "NOT_FOUND", Cause: fmt.Errorf("open x: %w", refused)}, []string{"NOT_FOUND: ", "open x: The parameter is incorrect."}},
		"a code alone":              {&agentapi.Error{Code: "NOT_FOUND"}, []string{"NOT_FOUND: "}},
		"a folder of somebody else": {local.ErrForeign, []string{"CONFLICT: "}},
		"a folder others can write": {fmt.Errorf("look: %w", windows.ErrUnprotected), []string{"CONFLICT: ", `C:\Program Files\Cave VPN`, "permissions"}},
	} {
		got := failure("install", `C:\Program Files\Cave VPN`, c.err)
		for _, w := range c.want {
			if !strings.Contains(got, w) {
				t.Errorf("%s: %q does not say %q", name, got, w)
			}
		}
	}
}
