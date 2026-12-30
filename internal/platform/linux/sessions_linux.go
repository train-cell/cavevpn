package linux

import (
	"context"
	"errors"
	"strconv"

	"github.com/godbus/dbus/v5"
)

// SignedIn asks logind, which counts every session: in front of the screen,
// behind another one and over SSH. known is false when nobody could say it, as
// on a computer without logind.
func SignedIn(ctx context.Context, uid string) (in, known bool) {
	n, err := strconv.ParseUint(uid, 10, 32)
	if err != nil {
		return false, false
	}
	c, err := connectBus(ctx)
	if err != nil {
		return false, false
	}
	defer c.Close()
	var path dbus.ObjectPath
	if err := c.Object(logindName, logindPath).CallWithContext(ctx, logindName+".Manager.GetUser", 0, uint32(n)).Store(&path); err != nil {
		return false, nobodyThere(err)
	}
	state, err := property[string](ctx, c.Object(logindName, path), logindName+".User", "State")
	if err != nil {
		return false, nobodyThere(err)
	}
	return hasSession(state), true
}

// nobodyThere reports whether logind said that it knows no such user, also when
// that one left between the two questions.
func nobodyThere(err error) bool {
	var e dbus.Error
	return errors.As(err, &e) && (e.Name == logindName+".NoSuchUser" || e.Name == "org.freedesktop.DBus.Error.UnknownObject")
}

// hasSession is false for "lingering" and "closing". Services of that person may
// go on then, but nobody is signed in.
func hasSession(state string) bool {
	return state == "active" || state == "online" || state == "opening"
}
