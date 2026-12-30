package darwin

import "context"

// SignedIn reads the sessions that macOS lists itself, also those behind another
// one after a fast user switch. Somebody who is here only over SSH is not among
// them. known is false when the system did not say.
func SignedIn(ctx context.Context, uid string) (in, known bool) {
	out, err := system{}.run(ctx, sessionsScript, scutil)
	if err != nil {
		return false, false
	}
	return parseSessions(out, uid)
}
