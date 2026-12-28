"""The app and the test agent as two programs, with a temporary home folder.

Scripts that use this take the two programs as their first arguments. On Linux
they need a display, a window manager, a session bus and the desktop stand-in.
"""
import contextlib
import json
import os
import shutil
import subprocess
import sys
import tempfile
import threading
import time
from pathlib import Path

HERE = Path(__file__).resolve().parent
LINUX = sys.platform.startswith("linux")
APP, AGENT = (os.path.abspath(p) for p in sys.argv[1:3])


@contextlib.contextmanager
def home_folder():
    """A home that several stages share."""
    path = tempfile.mkdtemp(prefix="cavevpn-home-")
    try:
        yield path
    finally:
        shutil.rmtree(path, ignore_errors=True)


class Program:
    """A process that prints lines of JSON and takes orders."""

    def __init__(self, *command, env=None):
        self.lines = []
        self.process = subprocess.Popen(
            command, env=env, stdin=subprocess.PIPE, stdout=subprocess.PIPE, text=True, bufsize=1
        )
        threading.Thread(target=self._read, daemon=True).start()

    def _read(self):
        for line in self.process.stdout:
            self.lines.append(json.loads(line))

    def order(self, text):
        self.process.stdin.write(text + "\n")
        self.process.stdin.flush()

    def wait(self, wanted, seconds=8.0, since=0):
        """The first line for which `wanted` gives something."""
        end = time.time() + seconds
        while time.time() < end:
            for line in self.lines[since:]:
                found = wanted(line)
                if found is not None:
                    return found
            time.sleep(0.02)
        return None

    def stop(self):
        if self.process.poll() is None:
            self.process.terminate()
            try:
                self.process.wait(5)
            except subprocess.TimeoutExpired:
                self.process.kill()
                self.process.wait()


class Stage:
    def __init__(self, state="OFF", arguments=(), home=None, tray=True, agent=True, env=None, user=None, address=None):
        self.folder = tempfile.mkdtemp(prefix="cavevpn-")
        root = Path(self.folder)
        self.home = Path(home or root / "home")
        self.home.mkdir(exist_ok=True)
        self.address = address or str(root / "a.sock")
        self.user = user
        self.state = state
        self.count = 0
        self.desktop = None
        if LINUX:
            flags = ["--follow"] if tray else ["--no-tray"]
            self.desktop = Program(sys.executable, str(HERE / "desktop_services.py"), *flags)
            assert self.desktop.wait(lambda l: l.get("ready")), "the desktop stand-in started"
        self.agent = None
        if agent:
            self.start_agent()
        self.env = {
            **os.environ,
            "HOME": str(self.home),
            "CFFIXED_USER_HOME": str(self.home),
            "CAVEVPN_AGENT_SOCKET": self.address,
            "CAVEVPN_TIMING": "1",
            **(env or {}),
        }
        self.env.pop("XDG_CONFIG_HOME", None)
        self.errors = []
        self.app = subprocess.Popen(
            [APP, *arguments], env=self.env, stdout=subprocess.DEVNULL, stderr=subprocess.PIPE, text=True
        )
        threading.Thread(target=self._read, daemon=True).start()

    def _read(self):
        for line in self.app.stderr:
            self.errors.append(line.strip())

    def __enter__(self):
        return self

    def __exit__(self, *_):
        for program in (self.agent, self.desktop):
            if program:
                program.stop()
        if self.app.poll() is None:
            self.app.terminate()
            try:
                self.app.wait(5)
            except subprocess.TimeoutExpired:
                self.app.kill()
                self.app.wait()
        # A web process may still write to its cache for a moment after the app.
        shutil.rmtree(self.folder, ignore_errors=True)

    def start_agent(self):
        user = ["setpriv", "--reuid", self.user, "--clear-groups"] if self.user else []
        self.agent = Program(*user, AGENT, self.address, self.state)
        assert self.agent.wait(lambda l: l.get("ready")), "the test agent started"

    @property
    def mark(self):
        return len(self.agent.lines)

    def said(self, key, seconds=8.0, since=0):
        """What the page reported under a name."""

        def wanted(line):
            text = line.get("probe", "")
            return text[len(key) + 1 :] if text.startswith(key + "=") else None

        return self.agent.wait(wanted, seconds, since)

    def all_said(self, key, since=0):
        texts = [l["probe"] for l in self.agent.lines[since:] if "probe" in l]
        return [t[len(key) + 1 :] for t in texts if t.startswith(key + "=")]

    def page(self, order, key=None, seconds=8.0):
        since = self.mark
        self.count += 1
        self.agent.order(f"order {order}#{self.count}")
        return self.said(key or order, seconds, since) if key != "" else None

    def requests(self, command, since=0):
        return [l for l in self.agent.lines[since:] if l.get("request") == command]

    def up(self):
        assert self.said("started", 60) is not None, f"the page started, app says {self.errors}"
        return self

    def tray(self):
        since = len(self.desktop.lines)
        self.desktop.order("tray")
        found = self.desktop.wait(lambda l: l if "tray" in l or "error" in l else None, 5, since)
        return found if found and "tray" in found else {"tray": ["", ""], "icon": None}

    def tray_history(self, since=0.0):
        """Everything the tray showed after a moment, without exception."""
        return [(l["at"], l["followed"]) for l in self.desktop.lines if "followed" in l and l["at"] > since]

    def window(self):
        """The visible window with the app's title, on Linux."""
        found = subprocess.run(
            ["xdotool", "search", "--onlyvisible", "--name", "^Cave VPN$"], capture_output=True, text=True
        )
        return found.stdout.split()[:1]

    def in_front(self):
        """Keys go to the window with the focus, which comes after it is seen."""
        focus = subprocess.run(["xdotool", "getactivewindow"], capture_output=True, text=True).stdout.split()
        return bool(focus) and focus[0] in self.window()

    def until(self, check, seconds=8.0):
        end = time.time() + seconds
        while time.time() < end:
            if check():
                return True
            time.sleep(0.05)
        return False

    def ended(self, seconds=8.0):
        try:
            return self.app.wait(seconds)
        except subprocess.TimeoutExpired:
            return None
