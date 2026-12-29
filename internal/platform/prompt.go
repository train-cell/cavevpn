package platform

import "context"

type promptKey struct{}

// WithPrompt returns a context through which an adapter reports that the
// system is asking the person for permission. f must return quickly.
func WithPrompt(ctx context.Context, f func(open bool)) context.Context {
	return context.WithValue(ctx, promptKey{}, f)
}

// Prompt reports a prompt the system really shows. An adapter calls it with
// true when the prompt opens and with false when it was answered. It never
// guesses, and the call does nothing when nobody listens.
func Prompt(ctx context.Context, open bool) {
	if f, ok := ctx.Value(promptKey{}).(func(bool)); ok && f != nil {
		f(open)
	}
}
