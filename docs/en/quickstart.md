# Quick start

[Ελληνικά](../el/quickstart.md)

There is no release yet. You can look at the app without risk, or build a package yourself. What has been proven on which system is in the [feature matrix](../feature-matrix.md).

## Look first

You need git, [Node.js](https://nodejs.org) 22 or later, [pnpm](https://pnpm.io) (`npm install -g pnpm@12`) and Python 3.9 or later.

```bash
git clone https://github.com/train-cell/cavevpn.git
cd cavevpn
pnpm install --frozen-lockfile
python3 tools/task.py demo
```

This opens the finished app with made-up data in your browser. It says so on every page, and nothing on your computer changes. `Ctrl+C` in the terminal ends it.

If you also have [Rust](https://rustup.rs), this makes a program of it, **Cave VPN Demo**, in the folder `dist`. On macOS you open it with a double click, on Linux it is a `.deb` to install, and on Windows an installer:

```bash
python3 tools/task.py demo-app
```

## Install

There is nothing to download yet, so you build the package yourself. Besides the tools above you need [Go](https://go.dev/dl/), Rust and a running [Docker](https://docs.docker.com/get-started/get-docker/). In the folder of the project, this says what is still missing:

```bash
python3 tools/task.py doctor
```

Then build the package for this computer and install it. The first time it takes long, because it also builds the resolver:

| System | How |
|---|---|
| Ubuntu 22.04 or later, Debian 12 or later | `python3 tools/task.py package`, then `sudo apt install ./dist/cave-vpn_*.deb` |
| Fedora | The same command, then `sudo dnf install ./dist/cave-vpn-*.rpm` |
| macOS, Windows | Not ready. [A page for testers](testers.md) says how to build, install and remove it. Do not install it on a computer you need. |

So far the packages have run in our lab, on Ubuntu 24.04 and Fedora 44, with ARM as well as with Intel or AMD. Nobody has tried them on Ubuntu 22.04, on Debian or on a computer that somebody uses every day.

Afterwards **Cave VPN** is in the menu of your programs. Only the person who installed it may use the app. Anybody else sees the line that an administrator has to run for them.

## Choose where you start

The app asks at its first start. You can change your mind later, and you can leave the guide at every step without turning anything on.

### I only want filters

You need nothing else, and your address does not change.

1. Choose **Local filters** in the guide, or open **Filters** later.
2. Choose who answers the DNS queries that are not blocked. The filters cannot run before you do.
3. Press **Turn filters on** in the last step of the guide. Later you find the same button on the map, with the profile **Local filters**.

Ads and trackers are on from the start. For phishing and malware, download a list first on the **Filters** page: the files that come with the app are only placeholders.

The window says that filters are on and the VPN is off. When a page does not open, **Why is it blocked?** names the list. More: [DNS and local filters](dns.md).

**Way back:** press **Turn filters off** on the map. The computer asks its names as before.

### I have a WireGuard file

1. Press **Add exit** and choose the `.conf` file. The guide has the same button in its last step.
2. Read what the app found. A file that wants to run commands is refused.
3. Give it a name and a place, and save. Saving does not connect.
4. Press **Connect**. It is one press, because the app has already made the profile **VPN**: straight to your exit, with the DNS of the exit, and nothing that starts by itself.

Websites now see the address of that server. A country you gave the exit is your own note. It proves nothing about where the server stands.

**Way back:** press **Disconnect**. Websites see your own address again. The exit stays in the list until you remove it.

### I want an exit of my own

You need a Linux server in the country whose address you want, for example a rented one, and a package for it that you build first. The app shows every command: [exit server](exit.md).

### I want filters and an exit for every device at home

You need a Linux computer or a virtual machine at home that stays on: [home gateway](gateway.md). It serves devices inside your home network only. When you are away you cannot reach it.

## What the window tells you

| It says | It means |
|---|---|
| **VPN is off** | Traffic takes its usual way, and websites see your own address. |
| **External exit active** | Tunnel, DNS and block were checked. Traffic goes out at the exit. |
| **Limited protection** | It works, but one thing is not proven, for example that nothing leaves beside the tunnel. The line under it says which. |
| **Internet is cut for protection** | The tunnel is gone and nothing gets out beside it. Press **Try again** or **Disconnect**. |
| **Protection not confirmed** | A check failed, so traffic may leave without protection. The line under it says what is wrong. |

Green appears only while the proof is fresh. If the service stops answering, green goes away.

## Two ways to be protected

You choose in **Profiles**, under **If protection is lost**.

- **I decide.** Blocks when the tunnel drops or the app cannot go on with it, until the connection is back or you disconnect. You can pause it for 5, 15 or 30 minutes, and the pause says what it opens. When it ends, everything is closed until the connection is back, or until you disconnect. After a restart of the computer it is off, and a first connection that fails changes nothing.
- **Block**, the strict mode. Nothing leaves outside the tunnel, not even after a crash or while the computer starts. It has no pause. Two gaps remain. If the power fails in the moment after you press connect, before the block is on the disk, the next start is open until the service has connected again. And a Docker container with an address of its own on the real network card (`macvlan`, `ipvlan`) goes past it. **Combined protection** adds the filters and cannot be weakened.

macOS cannot keep the strict promise while it starts, so the app does not offer it there. **On Windows the block does not hold for virtual machines.** In a test, a container of Hyper-V sent two questions for names past it while there was no tunnel. WSL 2 and Windows Sandbox are not tried and may do the same. Close them before you rely on the block.

A printer or another device at home stays reachable if you add a rule for it in **Firewall**. The rule names one service on one network and can end by itself.

**Access to the local network** in a profile opens the whole network at home, once you have marked it as trusted. One range stays closed: the one that the tunnel of your exit uses itself, most often the addresses that begin with `10.`. If your devices at home have such addresses too, add a rule for each device instead.

## When something is wrong

**[When it does not work](trouble.md)** asks you what you see and leads you to the answer: a sign-in page, another VPN, a gateway that sleeps, a wrong address, a lost connection.

`cavevpn status` says in a terminal what the service does right now, and `cavevpn speed` measures your line. Neither needs administrator rights.

If the app does not open, or the Internet stays cut, these work without the app, without the service and without the Internet:

```bash
sudo cavevpn doctor     # what is in place
sudo cavevpn recover    # asks, then gives the network back
```

If the app says that the settings cannot be read, stop the service and type `sudo cavevpn restore-settings`. It brings back the copy of the day (`agent.db.backup`), says from when it is, and asks first. Without a stopped service it tells you how to stop it.

On Windows, in a terminal with administrator rights: `& "$env:ProgramFiles\Cave VPN\cavevpn.exe" doctor`, and `recover`. On a gateway or an exit server: `sudo cavectl doctor`. [More](../ipc.md#when-nobody-answers)

## Remove it

```bash
sudo apt remove cave-vpn    # keeps your settings and exits
sudo apt purge cave-vpn     # deletes them too
```

On macOS and Windows: [the page for testers](testers.md). On Fedora: `sudo dnf remove cave-vpn`, and delete `/var/lib/cavevpn` yourself if you want the settings gone. The connection ends first and the network is given back. If that is not possible, the removal stops and says what to do. Other VPNs and your own firewall rules are not touched.

## What next

[Everyday use](everyday.md): a film evening, a Wi-Fi you do not know, a filter you want to try, a new key.

## Check it yourself

You do not have to believe us: [how to check Cave VPN](verify.md).
