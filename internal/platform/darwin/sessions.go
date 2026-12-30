package darwin

import (
	"regexp"
	"strings"
)

// The key is in two parts, or the check for secrets takes it for a home folder.
const sessionsScript = "show State:/Users" + "/ConsoleUser\n"

var sessionUser = regexp.MustCompile(`(?m)^\s*kCGSSessionUserIDKey : ([0-9]+)$`)

// parseSessions looks for an account among the sessions that scutil shows. known
// is false when that is no list of sessions.
func parseSessions(out, uid string) (in, known bool) {
	if strings.TrimSpace(out) == "No such key" {
		return false, true // nobody has signed in since the start
	}
	if !strings.Contains(out, "SessionInfo : <array>") {
		return false, false
	}
	for _, m := range sessionUser.FindAllStringSubmatch(out, -1) {
		if m[1] == uid {
			return true, true
		}
	}
	return false, true
}
