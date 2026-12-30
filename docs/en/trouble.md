# When it does not work

[Ελληνικά](../el/trouble.md)

Look at the big line in the window first, then at the small one under it: it gives the reason. In a terminal, `cavevpn status` says the same.

```mermaid
flowchart TD
  start{"Does the app open, and does<br/>its service answer?"}
  start -->|No| recover["<b>Recover</b> in a terminal"]
  start -->|Yes| says{"What does the window say?"}
  says -->|"Internet is cut<br/>for protection"| away{"Does this network want<br/>a sign-in on its page?"}
  away -->|Yes| hotel["<b>Disconnect</b>, sign in,<br/>connect again"]
  away -->|No| exit["<b>Wait</b>. If it stays, look at<br/>the exit or the gateway"]
  says -->|"Protection not confirmed"| why["Do what the small line says,<br/>then <b>try again</b>"]
  says -->|"Limited protection"| limited["<b>Wait</b>. It works, and the<br/>small line names what is missing"]
  says -->|"VPN is off, and there is<br/>still no Internet"| recover
  says -->|"All is well, but one<br/>page does not open"| page["Ask <b>Why is it blocked?</b>"]
```

## Four ways out

| | When | What happens to your traffic |
|---|---|---|
| **Wait** | The exit, the network or the names are away for a moment. The app goes on by itself. | Stays closed, or stays in the tunnel |
| **Try again** | You changed something: another network, the server is on again, the other VPN is closed | Stays closed until the connection is proven |
| **Disconnect** | You want the Internet without the VPN, for example for a sign-in page | **Goes out without the VPN**, and websites see your own address |
| **Recover** | The app does not open, or the Internet is still cut after you disconnected | As with Disconnect |

Recovery works without the app, without the service and without the Internet. The first command only looks, the second asks before it does anything:

```bash
sudo cavevpn doctor
sudo cavevpn recover
```

On Windows, in a terminal with administrator rights: `& "$env:ProgramFiles\Cave VPN\cavevpn.exe" doctor`, then `recover`. On a gateway or an exit server: `sudo cavectl doctor`.

To go back after any of the four, press **Connect** again. Your exits, profiles and settings stay.

## The exit does not answer

*Internet is cut for protection. The exit did not answer.* Or: *The connection to the exit was lost.*

<img src="../images/blocked-en.webp" width="620" alt="The window while traffic is blocked: a red box says that nothing leaves until protection is back, beside it the button Try again, below it Disconnect. The servers are made up.">

1. **A sign-in page?** In a hotel, a café or a train, see the next heading. The app often cannot tell this from a dead exit.
2. **Is the server on?** For a server of your own, open the console of its provider and run `sudo cavectl doctor` there.
3. **Has it ever worked?** If not, the setup was probably never confirmed, or the provider's own firewall closes UDP port 51820. See [exit server](exit.md#when-something-is-wrong).
4. **Another network?** Try the hotspot of a phone. Some networks let no VPN through. Cave VPN does not hide that it is one.

Until it answers, choose another exit of yours or disconnect. No other exit is ever chosen for you.

## A network that wants a sign-in

A page of a hotel cannot open while everything is closed, and Cave VPN opens nothing for it by itself. Only Linux with NetworkManager can name the page as the reason. Everywhere else you see that the exit does not answer.

1. **Disconnect.** From here on your traffic goes out without the VPN, so do nothing else yet.
2. Open any page. The sign-in page appears. If it does not, try `http://example.com`.
3. Sign in, then press **Connect**.

If a profile connects by itself on unknown Wi-Fi, it begins again only on another network or when you press Connect.

## The Internet stays cut after you disconnected

1. Wait while the window says *Disconnecting and checking settings*.
2. Run `sudo cavevpn doctor`. It lists what is still in place and who put it there.
3. Run `sudo cavevpn recover`. It takes back only what belongs to Cave VPN.
4. If nothing of ours is left and it still does not work, the cause is elsewhere: the router, another VPN or another firewall.

## Pages do not open, but the VPN is on

| The small line says | Do this |
|---|---|
| No answer to a DNS question came in time | Wait. The VPN works, only names are late. |
| The DNS provider does not answer | Wait, or choose another one in **Filters**. |
| The DNS provider did not prove who it is | See [certificates](#a-certificate-does-not-fit-or-has-expired). |
| Another program uses the DNS port | Close the other DNS program, or choose a profile without local filters. |

Do not turn the protection off for this. If only **one** page does not open, type its name in **Filters** under **Why is it blocked?**. A list of ads or trackers can get an exception that ends by itself. More: [DNS and local filters](dns.md#when-something-does-not-work).

## Another VPN is running

*Traffic does not go through the tunnel any more*, *A route goes outside the tunnel* or *Another program changed the tunnel*.

Two VPNs want the same routes. Turn the other one off in its own app, then press **Try again**. Cave VPN takes back only its own settings and never ends another VPN. To go back to the other one, disconnect here first.

## The address of the exit is unknown or wrong

Nobody checks which address websites see until you enter a service for it in **Settings**, under **Public IP check service**. The service then sees the address of your exit, right after connecting and every five minutes.

| Details says | It means | Do this |
|---|---|---|
| No expected IP is set | You entered no service, or nobody has said which address is right | Enter a service, press **Show IP** in **Details**, and compare the address with the one of your server |
| Seen, not confirmed by you | A service saw an address | Confirm it only if it is the one of your server |
| The check service did not answer | Nothing is known now | Wait, or enter another service. The connection stays |
| **It is not the expected one** | Your traffic leaves somewhere else than you think | Do not accept it. Ask whoever runs the exit. If the server really got a new address, accept the new one in **Details** |

A wrong address stops a profile that is set to **Block** or to **Block without a confirmed IP**. In the others the window says that the protection is not confirmed. Silence never makes a wrong address right.

## The home gateway

| What you see | Do this |
|---|---|
| The invitation has expired | It works for five minutes. Make a new one in the panel, under **Devices**. |
| The gateway has not approved this computer yet | Accept the key in the panel, then press **Try again** in the app. You have another five minutes. |
| The code is not the one the gateway shows | **Stop.** Compare both again on the two screens. If they differ, cancel and begin with a new invitation. |
| The gateway cannot be reached, or does not answer | It is off, asleep, or you are not at home. It works only inside your home network. Wake it and wait: the connection goes on by itself. Turn sleep off on that computer. |
| The gateway gives this computer another path | Choose the profile that fits, or change the group in the panel. |
| The gateway no longer accepts this computer | It was removed. Leave the gateway in **Devices and gateway** and ask for a new invitation. |
| The active protection closes the way to the gateway | Disconnect, join, then connect again. |

You need the Internet before the gateway is back? Press **Disconnect**. The computer then goes out as if there were no gateway.

## A certificate does not fit or has expired

*Did not prove who it is* means that the certificate of the other side is not valid for its name, or not valid today.

1. **Look at the clock of this computer.** A wrong date is the usual cause.
2. Try another network. If it works there, somebody on the first one is interfering.
3. If only one provider is affected, its certificate may have expired. Choose another one.

This concerns the DNS provider, the service that checks your address, and the sources of the filter lists. The old list stays when a new one cannot be fetched. WireGuard has no certificates, and the gateway makes its own again by itself. An exit file or an invitation can have an end date: ask for a new one.

## The settings cannot be read

*The settings cannot be read. The file was left as it is.* Disconnecting still works. The service makes a copy once a day, and you put it back by hand. On Linux:

```bash
sudo systemctl stop cavevpn-agent
sudo sh -c 'cd /var/lib/cavevpn/agent && mkdir damaged && mv agent.db* damaged/ && cp -p damaged/agent.db.backup agent.db'
sudo systemctl start cavevpn-agent
```

The damaged files are then in the folder `damaged`. To go back, stop the service, move them out of there and start it again. If there is no copy, the service starts with empty settings, and you add your exits again.

The other systems have the same files in another folder, and nobody has tried this there:

| System | Folder | Stop and start, as administrator |
|---|---|---|
| macOS | `/Library/Application Support/Cave VPN/agent` | `launchctl bootout system/io.github.train-cell.cavevpn.agent`, then restart the Mac |
| Windows | `C:\ProgramData\Cave VPN\agent` | `Stop-Service CaveVPNAgent`, `Start-Service CaveVPNAgent` |

## Still stuck

Open **Metrics**, press **Preview diagnostics** and read the file. It holds no names, addresses or keys. Then [open an issue](https://github.com/train-cell/cavevpn/issues/new/choose). If traffic left beside the tunnel, tell us [privately](../../SECURITY.md) instead.
