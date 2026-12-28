package main

import (
	"regexp"
	"strings"
)

// account is a Windows account with its name in the form DOMAIN\name.
type account struct{ sid, name string }

// personSID is the form of an account that somebody signs in with, local or in
// a domain (5-21) or in Entra ID (12-1). The system, services and most groups
// look different.
var personSID = regexp.MustCompile(`^S-1-(5-21|12-1)(-[0-9]{1,10}){4}$`)

// whoInstalls returns the identifier of the person who started the setup, or
// nothing when that is not certain.
//
// The setup may run as somebody else: a person without administrator rights
// types the password of an administrator, and Windows starts it as that
// administrator. The session still belongs to the person, so session, the name
// signed in there, decides.
func whoInstalls(session string, runsAs account, lookup func(name string) (sid string, err error)) string {
	domain, name, ok := strings.Cut(session, `\`)
	if !ok || domain == "" || name == "" {
		return "" // a service or a remote command has nobody at the screen
	}
	sid := runsAs.sid
	if !strings.EqualFold(session, runsAs.name) {
		var err error
		if sid, err = lookup(session); err != nil {
			return ""
		}
	}
	if !personSID.MatchString(sid) {
		return ""
	}
	return sid
}
