#!/usr/bin/env python3
"""Reads the window as a screen reader does, and what the tray and the terminal
say at the same moment. Runs as the person at the screen.

    window.py press NAME    press the button with this name
    window.py find WORDS    whether something says these words
    window.py look          one look at all places, as a line of JSON
    window.py watch         a look after the other, until somebody stops it
"""
import json
import os
import subprocess
import sys
import time

import dbus
import dbus.bus

FACE = "org.a11y.atspi."
session = dbus.SessionBus()
launcher = session.get_object("org.a11y.Bus", "/org/a11y/bus")
bus = dbus.bus.BusConnection(str(launcher.GetAddress(dbus_interface="org.a11y.Bus")))


class Node:
    def __init__(self, name, path):
        self.at = bus.get_object(name, path, introspect=False)

    def ask(self, what, *args, face="Accessible"):
        return getattr(self.at, what)(*args, dbus_interface=FACE + face, timeout=3)

    def name(self):
        return str(self.at.Get(FACE + "Accessible", "Name", dbus_interface=dbus.PROPERTIES_IFACE, timeout=3)).replace("\n", " ")

    def faces(self):
        return {str(f).removeprefix(FACE) for f in self.ask("GetInterfaces")}

    def children(self):
        return [Node(str(n), str(p)) for n, p in self.ask("GetChildren")]

    def words(self):
        """Its name, or its text if nothing below it says more."""
        if name := self.name():
            return [name]
        text = str(self.ask("GetText", 0, -1, face="Text")) if "Text" in self.faces() else ""
        return [text] if text.strip("\ufffc\n ") else []


def tree(node, places=False):
    """Everything below a node. The long lists of places say nothing about the connection."""
    for child in node.children():
        yield child
        if places or child.name() != "Places":
            yield from tree(child, places)


def app():
    for one in Node("org.a11y.atspi.Registry", "/org/a11y/atspi/accessible/root").children():
        if one.name() == "cave-vpn":
            return one
    return None


def window():
    """The words of the state, and everything the panel of the connection says."""
    shown = {"state": None, "panel": []}
    here = app()
    if here is None:
        return None
    for node in tree(here):
        name = node.name()
        if name == "Protection state":
            shown["state"] = next((w for n in tree(node) for w in n.words()), None)
        elif name == "Connection" and node.children():
            shown["panel"] = [w for n in tree(node) for w in n.words()]
    return shown


def press(name):
    here = app()
    for node in tree(here, places=True) if here else ():
        if (node.name() + " ").startswith(name + " ") and "Action" in node.faces():
            return bool(node.ask("DoAction", 0, face="Action"))
    return False


def find(words):
    here = app()
    return any(words in w for node in (tree(here) if here else ()) for w in node.words())


def tray():
    """The icon that is there now. An app that died takes its own along."""
    try:
        # The D-Bus library complains in there when the app dies.
        lines = [x for x in open(os.environ["XDG_RUNTIME_DIR"] + "/tray.log").read().split("\n")[:-1] if x.startswith("{")]
    except FileNotFoundError:
        return None
    last = None
    for line in map(json.loads, lines):
        last = None if "registered" in line or "unregistered" in line else line.get("followed", last)
    return last and last["tray"]


def terminal(*more):
    r = subprocess.run(["cavevpn", "status", "--lang", "en", *more], capture_output=True, text=True, timeout=20)
    return r.returncode, r.stdout


def service():
    code, text = terminal("--json")
    now = json.loads(text) if text else {}
    return code, {k: now.get(k) for k in ("revision", "state", "operation", "reasonCode")}


def look():
    began = time.time()
    code, now = service()
    words = terminal()[1].splitlines()
    try:
        seen = window()
    except dbus.DBusException:  # it closes, or it changes while it is read
        seen = None
    icon = tray()
    # Only if nothing changed meanwhile do all of them speak about the same moment.
    same = service() == (code, now)
    return {"at": began, "took": round(time.time() - began, 3), "same": same, "code": code, **now, "terminal": words, "window": seen, "tray": icon}


def main():
    order = sys.argv[1]
    if order == "press":
        sys.exit(not press(sys.argv[2]))
    if order == "find":
        sys.exit(not find(sys.argv[2]))
    print(json.dumps(look()), flush=True)
    while order == "watch":
        time.sleep(0.05)
        print(json.dumps(look()), flush=True)


main()
