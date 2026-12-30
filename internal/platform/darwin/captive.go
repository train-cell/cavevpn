package darwin

import (
	"context"
	"regexp"
	"strings"
)

// macOS looks for a sign-in page by itself whenever a Wi-Fi network is joined, and
// notes what it found. This reads the note and asks nobody.
//
// Apple describes the note nowhere. So only the words that are clear count, and
// with everything else nobody knows.
var captiveStage = regexp.MustCompile(`(?m)^\s*Stage : (\S+)$`)

func captiveScript(card string) string {
	return "show State:/Network/Interface/" + card + "/CaptiveNetwork\n"
}

func parseCaptive(out string) *bool {
	yes, no := true, false
	stage := captiveStage.FindStringSubmatch(out)
	switch {
	case strings.Contains(out, "WaitingOnUI : TRUE"):
		return &yes
	case stage == nil:
		return nil
	case stage[1] == "UIRequired" || stage[1] == "PresentingUI":
		return &yes
	case stage[1] == "Online":
		return &no
	}
	return nil
}

func (a *Adapter) captive(ctx context.Context, card string) *bool {
	out, err := a.sys.run(ctx, captiveScript(card), scutil)
	if err != nil {
		return nil
	}
	return parseCaptive(out)
}

func boolText(b *bool) string {
	switch {
	case b == nil:
		return "?"
	case *b:
		return "yes"
	}
	return "no"
}

// portalLooks is how often a new network is looked at again with the slow check.
// macOS needs some seconds to find the page, and it tells nobody.
const portalLooks = 4

// checkPortal notices a page that was found, and that somebody signed in there.
func (o *observer) checkPortal(ctx context.Context) {
	if o.card == "" || o.looks == 0 && o.portal != "yes" {
		return
	}
	o.looks = max(o.looks-1, 0)
	if boolText(o.a.captive(ctx, o.card)) != o.portal {
		o.reportNetwork(ctx, false)
	}
}
