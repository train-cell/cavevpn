package darwin

import "testing"

// What scutil prints when one person sits in front of the screen and another
// one is signed in behind.
const twoSessions = `<dictionary> {
  GID : 20
  Name : ann
  SessionInfo : <array> {
    0 : <dictionary> {
      kCGSSessionAuditIDKey : 100024
      kCGSSessionGroupIDKey : 20
      kCGSSessionIDKey : 257
      kCGSSessionOnConsoleKey : TRUE
      kCGSSessionUserIDKey : 501
      kCGSSessionUserNameKey : ann
      kCGSessionLoginDoneKey : TRUE
    }
    1 : <dictionary> {
      kCGSSessionAuditIDKey : 100031
      kCGSSessionIDKey : 258
      kCGSSessionOnConsoleKey : FALSE
      kCGSSessionUserIDKey : 502
      kCGSSessionUserNameKey : bob
      kCGSessionLoginDoneKey : TRUE
    }
  }
  UID : 501
}
`

func TestSessions(t *testing.T) {
	for _, c := range []struct {
		out, uid  string
		in, known bool
	}{
		{twoSessions, "501", true, true},
		{twoSessions, "502", true, true},
		{twoSessions, "50", false, true},
		{twoSessions, "503", false, true},
		{twoSessions, "257", false, true}, // the number of a session
		{"  No such key\n", "501", false, true},
		{"", "501", false, false},
		{"something else\n", "501", false, false},
	} {
		if in, known := parseSessions(c.out, c.uid); in != c.in || known != c.known {
			t.Errorf("%s in %.20q: %v %v", c.uid, c.out, in, known)
		}
	}
}
