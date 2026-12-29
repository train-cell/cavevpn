#!/usr/bin/env python3
"""Stands in for a Linux desktop: a notification service and a tray host.

Prints every notification as a line of JSON and takes orders on standard
input: `tray` shows the icon and its menu, `click TEXT` chooses a menu item,
`press` clicks the last notification, `leave` removes the tray host, `follow`
prints the tray whenever it changes from now on.
"""
import json
import sys
import time

import dbus
import dbus.service
from dbus.mainloop.glib import DBusGMainLoop
from gi.repository import GLib

DBusGMainLoop(set_as_default=True)
bus = dbus.SessionBus()
loop = GLib.MainLoop()
WATCHER = "org.kde.StatusNotifierWatcher"
ITEM = "org.kde.StatusNotifierItem"
MENU = "com.canonical.dbusmenu"


def say(**line):
    print(json.dumps(line, ensure_ascii=False), flush=True)


class Notifications(dbus.service.Object):
    last = 0

    @dbus.service.method("org.freedesktop.Notifications", in_signature="susssasa{sv}i", out_signature="u")
    def Notify(self, app, replaces, icon, title, body, actions, hints, timeout):
        number = int(replaces) or Notifications.last + 1
        Notifications.last = number
        say(notification=number, replaces=int(replaces), title=str(title), body=str(body))
        return dbus.UInt32(number)

    @dbus.service.method("org.freedesktop.Notifications", in_signature="u")
    def CloseNotification(self, number):
        say(withdrawn=int(number))

    @dbus.service.signal("org.freedesktop.Notifications", signature="us")
    def ActionInvoked(self, number, action):
        pass


class Watcher(dbus.service.Object):
    items = []

    @dbus.service.method(WATCHER, in_signature="s", sender_keyword="sender")
    def RegisterStatusNotifierItem(self, service, sender=None):
        global last_look
        last_look = None  # of another icon
        item = str(service if not service.startswith("/") else sender)
        Watcher.items.append(item)
        say(registered=len(Watcher.items))
        # Like a real desktop, which takes the icon away when its app is gone.
        bus.watch_name_owner(item, lambda owner: owner or say(unregistered=item))

    @dbus.service.method(WATCHER, in_signature="s")
    def RegisterStatusNotifierHost(self, service):
        pass

    @dbus.service.method("org.freedesktop.DBus.Properties", in_signature="ss", out_signature="v")
    def Get(self, interface, name):
        return self.GetAll(interface)[name]

    @dbus.service.method("org.freedesktop.DBus.Properties", in_signature="s", out_signature="a{sv}")
    def GetAll(self, interface):
        return {
            "IsStatusNotifierHostRegistered": dbus.Boolean(True),
            "ProtocolVersion": dbus.Int32(0),
            "RegisteredStatusNotifierItems": dbus.Array(Watcher.items, signature="s"),
        }


def menu():
    item = bus.get_object(Watcher.items[-1], "/StatusNotifierItem")
    read = dbus.Interface(item, "org.freedesktop.DBus.Properties")
    props = read.GetAll(ITEM)
    proxy = dbus.Interface(bus.get_object(Watcher.items[-1], props["Menu"]), MENU)
    _, (_, _, children) = proxy.GetLayout(0, -1, dbus.Array([], signature="s"))
    rows = [(int(c[0]), str(c[1].get("label", "")), bool(c[1].get("enabled", True))) for c in children]
    return props, proxy, rows


def look():
    """The icon and the menu come in two answers. If the app changes them in
    between, the pair was never on the screen, so it has to come twice."""
    before = None
    while (now := look_once()) != before:
        before = now
    return now


def look_once():
    props, _, rows = menu()
    pixels = props.get("IconPixmap") or []
    return {
        "tray": [r[1] for r in rows if r[1]],
        "tip": str(props["ToolTip"][2]) if "ToolTip" in props else str(props.get("Title", "")),
        # A short number that changes with the picture.
        "icon": sum((i + 1) * b for i, b in enumerate(bytes(pixels[0][2]))) % 1000003 if pixels else None,
    }


def show_tray():
    say(**look())


last_look = None


def follow():
    global last_look
    try:
        now = look()
    except Exception:  # noqa: BLE001 - the app is not there yet, or not any more
        return True
    if now != last_look:
        last_look = now
        say(followed=now, at=time.time())
    return True


def click(label):
    _, proxy, rows = menu()
    number = next(r[0] for r in rows if r[1] == label)
    proxy.Event(number, "clicked", dbus.Int32(0, variant_level=1), dbus.UInt32(0))
    say(clicked=label)


watcher_name = None


def obey(source, _):
    line = source.readline()
    if not line:
        loop.quit()
        return False
    order, _, rest = line.strip().partition(" ")
    try:
        if order == "tray":
            show_tray()
        elif order == "click":
            click(rest)
        elif order == "press":
            notifications.ActionInvoked(dbus.UInt32(Notifications.last), "default")
        elif order == "follow":
            follow()
            GLib.timeout_add(20, follow)
        elif order == "leave":
            bus.release_name(WATCHER)
            say(left=True)
    except Exception as error:  # noqa: BLE001 - the test reads the reason
        say(error=str(error))
    return True


name = dbus.service.BusName("org.freedesktop.Notifications", bus)
notifications = Notifications(bus, "/org/freedesktop/Notifications")
if "--no-tray" not in sys.argv:
    watcher_name = dbus.service.BusName(WATCHER, bus)
    watcher = Watcher(bus, "/StatusNotifierWatcher")
if "--follow" in sys.argv:  # from the first moment on
    GLib.timeout_add(20, follow)
GLib.io_add_watch(sys.stdin, GLib.IO_IN | GLib.IO_HUP, obey)
say(ready=True)
loop.run()
