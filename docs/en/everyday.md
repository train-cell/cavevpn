# Everyday use

[Ελληνικά](../el/everyday.md)

Short recipes for the time after the [quick start](quickstart.md). Each one ends with the way back. When something goes wrong, read [When it does not work](trouble.md).

## A film evening

**First ask which device fetches the film.** With casting the TV fetches it itself, over your line at home, and the VPN of your computer does not cover it. With screen mirroring, or when you watch on the computer, the film comes through the computer and its exit.

1. In **Profiles** press **New profile**. Choose the type **Movie** and your exit, then press **Check** and **Apply**.
2. Choose this profile on the map and press **Connect**.
3. Before the film begins, open **Details**. Tunnel, DNS and leak block have to say *Confirmed*, as in this picture with made-up data:

   <img src="../images/details-en.webp" width="300" alt="The details of a connection. Tunnel authentication, real route, DNS, both exits and leak block each say Confirmed, with the time. Below, the public IP is the expected one.">

4. Watch. Start no speed test meanwhile: it uses up to 1 GB, and nothing stops you from it.

The profile keeps the exit that is in use, and asks the address service every 30 minutes instead of every 5. It relaxes no safety rule.

- **Names stop during the film.** What plays goes on, only new pages do not open. Wait, and leave the protection on.
- **The service refuses the exit.** Cave VPN does not get around that and never goes back to your home address in secret. Choose another exit of yours, or disconnect and watch without the VPN.
- **Casting finds no TV.** Add a rule for it in **Firewall**, with an end. It opens the control of this one TV.

**Way back:** choose your other profile, or press **Disconnect**. The rule for the TV ends by itself.

## A Wi-Fi that you do not know

You need an exit on the Internet, for example [your own server](exit.md). A gateway at home cannot be reached from outside.

At home, once:

1. Open the profile in **Profiles**. Under **Automatic connection** turn on **On Wi-Fi I do not trust**.
2. Under **Networks I trust** mark the network at home. It is known by more than its name, so another network with the same name does not count.
3. Leave **Access to the local network** off. For the strictest way choose **Block** under **If protection is lost**.

On the road:

1. Join the Wi-Fi. The app connects by itself. Look for *External exit active*.
2. If there is no Internet, the network probably wants a [sign-in on its page](trouble.md#a-network-that-wants-a-sign-in).
3. When you leave, press **Disconnect**. The connection stays otherwise, also at home.

This has been tried with a simulated Wi-Fi card on Linux, not with a real one.

**Way back:** turn the switch off again. Nothing else changes.

## Try the filters with a test name

`example.com` exists only for examples. Nobody misses it while you block it.

1. Turn the filters on and open `http://example.com` in a private window. It opens.
2. In **Filters**, under **Your own rules**, add `example.com`.
3. Close the private window, open a new one and try again. Now it must not open. **Why is it blocked?** names your own rule.

It still opens? Then this browser asks a DNS provider of its own. Turn off *Secure DNS* in its settings.

At a home gateway it is the same: **Filters**, **Block a name** in its panel, and the private window on a device that goes through the gateway.

**Way back:** remove the rule. After about ten seconds the page opens again.

## Change a key

A new key makes sense when a computer was lost, sold or in the hands of others. The old one keeps working until you remove it, so do that last.

| Key | How |
|---|---|
| Of this computer, at your exit server | **Add exit**, **My own server**, **One more**. Run the shown command on the server and bring the new file back, as in [the guide](exit.md#5-bring-the-file-home). Connect with it. Then remove the old one there: `sudo cavectl exit list` and `sudo cavectl exit remove --device <fingerprint>` |
| Of a phone at the home gateway | In the panel open the device, press **New key** and follow the steps. The phone scans a code and makes another key in the WireGuard app. The old one works until the phone has answered with the new one |
| Of a computer with Cave VPN at the home gateway | The same **New key** in the panel. On the computer that you are using the app then does the rest. If it is connected through the gateway, disconnect first |
| Of the exit server itself | `sudo cavectl uninstall` there, then set it up again. Every computer needs a new file |
| In a file of a provider | Get a new file from the provider. Then **Edit exit**, and under **New connection details** press **Choose file** |

At a home gateway, **Revoke access** is the better choice when somebody else could have the old key. It works at once.

**Way back:** none for a removed key. It is never accepted again. Until then, choose the old exit and connect.

## Looking after it

| What | How | Way back |
|---|---|---|
| A lost device | On the exit server `exit remove`, on the gateway **Revoke access** | A new invitation with a new key |
| Newer filter lists | **Filters**, **Update**. Nothing updates by itself | The old list stays when the new one is broken |
| Delete measurements | **Metrics**, **Delete history** | None |
| Copy the settings of the gateway | `sudo cavectl backup --out gateway.json` | `sudo cavectl restore gateway.json` |
| Remove everything | [Quick start](quickstart.md#remove-it), [gateway](gateway.md#update-and-remove), [exit server](exit.md#update-and-remove) | Install it again. Settings stay unless you delete them too |
