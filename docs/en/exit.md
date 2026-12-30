# Set up your own exit server

[Ελληνικά](../el/exit.md)

Websites see the address of the exit, not the one of your home. The exit is a Linux server that you rent or that stands somewhere else. Rent it in the country whose address you want. Once you have the package, this takes about ten minutes.

It works in our lab. Nobody has tried it yet on a server that was really rented, so keep the console of your provider open.

## What you need

- A server with Ubuntu 24.04 or Debian 13, 64 bit, and SSH access with sudo. The package needs Unbound 1.16 or newer, which both have. Ubuntu 22.04 does not.
- The console of the provider's website, in case SSH stops working.
- If the provider has a firewall of its own, open UDP 51820 there.

## 1. Build the package

There is no download yet. On your own computer, in the folder of the project:

```bash
pnpm install --frozen-lockfile
scripts/package.sh linux-x64
scp dist/cavevpn-gateway_*_amd64.deb dist/SHA256SUMS.txt you@server:
```

This is for a server with an Intel or AMD processor, as most rented ones are. For ARM write `linux-arm64` and `_arm64.deb`. The build needs Go, Rust, Node.js with pnpm and Python, and no Docker.

## 2. Get the command from the app

In Cave VPN press **Add exit** and choose **My own server**. The app makes a key pair, keeps the private key on your computer and shows the commands with the public key in them, plus a **fingerprint**.

For a home gateway instead of a computer, `sudo cavectl exits prepare` on the gateway shows the same.

## 3. Install and look

On the server, in the folder where the two files are:

```bash
sha256sum --check --ignore-missing SHA256SUMS.txt
sudo apt install ./cavevpn-gateway_*.deb
sudo cavectl exit init --device-key <publicKey> --dry-run
```

The dry run lists what opens, what stays reachable and what closes, and changes nothing. If the server runs a website too, add `--keep tcp/443`. If it says that the server only knows a private address, add `--endpoint` with the public one from the page of your provider. Whatever you add here belongs into the next command too.

## 4. Set it up

```bash
sudo cavectl exit init --device-key <publicKey>
```

Compare the fingerprint with the one in the app before you say yes. Then open a **new** SSH connection and run:

```bash
sudo cavectl exit confirm
```

You have five minutes. Without it the server goes back to what it was, so a wrong setting cannot lock you out.

## 5. Bring the file home

The setup wrote `cavevpn-exit.json`. It holds no private key. Copy it to your computer and open it in the app:

```bash
scp you@server:cavevpn-exit.json .
```

Give the exit a name and a place, save it, and press **Connect**. If you entered a **Public IP check service** in **Settings**, the app also compares the address that websites see with the one in the file. Without one it says that nobody has checked it. If the file declares an IPv4 and an IPv6 address, each of them needs an answer of its own.

## More computers

```bash
sudo cavectl exit add --device-key <publicKey> --label Laptop
sudo cavectl exit list
sudo cavectl exit remove --device <fingerprint>
```

Each computer has a key of its own. A removed key stops at once and is not accepted again.

## When something is wrong

```bash
sudo cavectl doctor
```

It checks the programs, the tunnel, the firewall and the names, and says what to do. If the app never gets an answer, the provider's own firewall is the usual reason. Everything else: [when it does not work](trouble.md).

| You are here | Way back |
|---|---|
| The package is installed (step 3) | `sudo apt purge cavevpn-gateway`. Nothing else has changed yet |
| It is set up, not confirmed (step 4) | Do nothing. After five minutes the server is as before |
| It is confirmed | `sudo cavectl uninstall`. The firewall and the settings of the server return to what they were |
| The file is in the app (step 5) | Remove the exit in the app. The server does not notice |

## Update and remove

Install the newer package over the old one, as in step 3.

Before you remove the exit, disconnect the computers that use it. One whose profile is set to **Block** has no Internet afterwards until somebody presses **Disconnect** there. Then, on the server:

```bash
sudo cavectl uninstall
sudo apt purge cavevpn-gateway
```

The keys and the list of computers are gone then. Remove the exit in the apps too.

## What an exit does not do

- It does not make you anonymous. The company that rents you the server sees the connections that leave it and knows who pays.
- It does not hide its own key from that company. The key is a file that only root can read, but a copy of the disk or a snapshot holds it.
- It does not know the names of websites by itself. It asks Quad9 over an encrypted connection. Quad9 sees the names and the address of the exit, not yours. If you prefer another provider, add `--resolver mullvad-dns` or `--resolver cloudflare-1111` to both `exit init` commands, or [your own name server](gateway.md#your-own-name-server).
- Some websites refuse addresses of data centres. Cave VPN tells you and does not change country by itself.
- Traffic between the exit and a website is as safe as the website's own encryption.
