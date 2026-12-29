# Set up your own exit server

Websites see the address of the exit, not the one of your home. The exit is a Linux server that you rent or that stands somewhere else. This takes about ten minutes.

## What you need

- A server with Ubuntu 24.04 or Debian 13, 64 bit, and SSH access with sudo. The package needs Unbound 1.16 or newer, which both have. Ubuntu 22.04 does not.
- The console of the provider's website, in case SSH stops working.
- If the provider has a firewall of its own, open UDP 51820 there.

## 1. Get the command from the app

In Cave VPN choose to add your own server. The app makes a key pair, keeps the private key on your computer and shows the commands with the public key in them, plus a **fingerprint**.

For a home gateway instead of a computer, `sudo cavectl exits prepare` on the gateway shows the same.

## 2. Install and look

On the server:

```bash
sha256sum --check --ignore-missing SHA256SUMS.txt
sudo apt install ./cavevpn-gateway_*.deb
sudo cavectl exit init --device-key <publicKey> --dry-run
```

The dry run lists what opens, what stays reachable and what closes, and changes nothing. If the server runs a website too, add `--keep tcp/443`.

## 3. Set it up

```bash
sudo cavectl exit init --device-key <publicKey>
```

Compare the fingerprint with the one in the app before you say yes. Then open a **new** SSH connection and run:

```bash
sudo cavectl exit confirm
```

You have five minutes. Without it the server goes back to what it was, so a wrong setting cannot lock you out.

## 4. Bring the file home

The setup wrote `cavevpn-exit.json`. It holds no private key. Copy it to your computer and open it in the app:

```bash
scp you@server:cavevpn-exit.json .
```

The app compares the address websites see with the one the file declares.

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

It checks the programs, the tunnel, the firewall and the names, and says what to do. If the app never gets an answer, the provider's own firewall is the usual reason.

## What an exit does not do

- It does not make you anonymous. The company that rents you the server sees the connections that leave it and knows who pays.
- It does not hide its own key from that company. The key is a file that only root can read, but a copy of the disk or a snapshot holds it.
- It does not know the names of websites by itself. It asks Quad9 over an encrypted connection. Quad9 sees the names and the address of the exit, not yours. If you prefer another provider, add `--resolver mullvad-dns` or `--resolver cloudflare-1111` to both `exit init` commands.
- Some websites refuse addresses of data centres. Cave VPN tells you and does not change country by itself.
- Traffic between the exit and a website is as safe as the website's own encryption.
