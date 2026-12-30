package windows

import (
	"context"
	"errors"
	"unsafe"

	"golang.org/x/sys/windows"
)

// SignedIn looks at the sessions of Windows. One that is disconnected counts:
// its programs go on running behind the one in front. Only the system account
// may ask whose a session is, and that is what the service runs as. known is
// false when Windows did not say.
func SignedIn(_ context.Context, sid string) (in, known bool) {
	var list *windows.WTS_SESSION_INFO
	var n uint32
	if err := windows.WTSEnumerateSessions(0, 0, 1, &list, &n); err != nil {
		return false, false
	}
	defer windows.WTSFreeMemory(uintptr(unsafe.Pointer(list)))
	known = true
	for _, s := range unsafe.Slice(list, n) {
		if s.SessionID == 0 || s.State == windows.WTSListen {
			continue // services, and the place where remote sessions arrive
		}
		who, err := sessionSID(s.SessionID)
		switch {
		case err == nil && who == sid:
			return true, true
		case err != nil && !errors.Is(err, windows.ERROR_NO_TOKEN): // the sign-in screen has none
			known = false
		}
	}
	return false, known
}

func sessionSID(session uint32) (string, error) {
	var t windows.Token
	if err := windows.WTSQueryUserToken(session, &t); err != nil {
		return "", err
	}
	defer t.Close()
	u, err := t.GetTokenUser()
	if err != nil {
		return "", err
	}
	return u.User.Sid.String(), nil
}
