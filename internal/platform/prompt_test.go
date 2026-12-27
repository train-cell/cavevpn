package platform

import (
	"context"
	"slices"
	"testing"
)

func TestPromptReachesTheListener(t *testing.T) {
	Prompt(context.Background(), true) // nobody listens: must not panic
	Prompt(WithPrompt(context.Background(), nil), true)

	var got []bool
	ctx, cancel := context.WithCancel(WithPrompt(context.Background(), func(open bool) { got = append(got, open) }))
	defer cancel()
	Prompt(ctx, true)
	Prompt(ctx, false)
	if !slices.Equal(got, []bool{true, false}) {
		t.Fatalf("listener saw %v", got)
	}
}
