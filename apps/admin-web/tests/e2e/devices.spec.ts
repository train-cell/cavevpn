import { createPrivateKey, createPublicKey } from "node:crypto";
import { readFile } from "node:fs/promises";
import { expect, join, noBarriers, test } from "./gateway";

test("a device joins only after both sides compared their codes", async ({ owner, gateway }) => {
  await owner.getByRole("button", { name: "Invite a device" }).click();
  await owner.getByRole("button", { name: "Invite a device" }).click();
  const dialog = owner.getByRole("dialog");
  await dialog.getByLabel("Name of the device").fill("Anna's phone");
  await dialog.getByRole("button", { name: "Create the invitation" }).click();
  const invitation = dialog.getByRole("group", { name: "Invitation" });
  await expect(invitation).toContainText("cavevpn-invite:");
  await expect(dialog.getByText(/[45]:\d\d/)).toBeVisible();
  await noBarriers(owner);

  const accept = dialog.getByRole("button", { name: "It matches, accept the device" });
  await expect(accept).toBeDisabled();
  await dialog.getByLabel("The device's public key").fill("this is not a key, although it is quite long...");
  await expect(dialog.getByText("This is not a WireGuard public key.")).toBeVisible();
  await expect(accept).toBeDisabled();
  const { key } = await gateway.ask({ do: "key", id: "Anna" });
  await dialog.getByLabel("The device's public key").fill(key!);
  await expect(dialog.getByText("The device has to show this code")).toBeVisible();

  // Another window can go on with it.
  await owner.keyboard.press("Escape");
  await owner.getByRole("button", { name: /Anna's phone/ }).click();
  await dialog.getByLabel("The device's public key").fill(key!);
  const invite = (await invitation.textContent())!;
  await accept.click();
  await expect(dialog.getByRole("heading", { name: "3. Confirm on the device" })).toBeVisible();
  await expect(owner.getByText("has joined")).toHaveCount(0);
  await gateway.ask({ do: "join", invite });
  await expect(dialog.getByText("“Anna's phone” has joined")).toBeVisible();
  await dialog.getByRole("button", { name: "Done" }).click();
  await expect(owner.getByRole("button", { name: /Anna's phone.*Never connected yet/ })).toBeVisible();
});

/** What a WireGuard app shows for the private key in its file. */
function publicHalf(key: string): string {
  const head = Buffer.from("302e020100300506032b656e04220420", "hex"); // X25519 in PKCS #8
  const own = createPrivateKey({ key: Buffer.concat([head, Buffer.from(key, "base64")]), format: "der", type: "pkcs8" });
  return createPublicKey(own).export({ format: "der", type: "spki" }).subarray(-32).toString("base64");
}

test("a phone scans a picture, a TV gets a file, and nobody has to type a key", async ({ owner, gateway }) => {
  await owner.getByRole("link", { name: "Devices" }).click();
  await owner.getByRole("button", { name: "Invite a device" }).click();
  const dialog = owner.getByRole("dialog");
  await dialog.getByLabel("Name of the device").fill("TV");
  await dialog.getByRole("button", { name: "Create the invitation" }).click();
  await dialog.getByRole("radio", { name: "Another WireGuard app" }).check();
  await expect(dialog.getByRole("img", { name: "QR code with the public settings of the gateway" })).toBeVisible();
  await noBarriers(owner);
  const [file] = await Promise.all([owner.waitForEvent("download"), dialog.getByRole("button", { name: "Download the file" }).click()]);
  expect(file.suggestedFilename()).toBe("cavevpn.conf");
  const content = await readFile(await file.path(), "utf8");
  expect(content).toMatch(/^\[Interface\]\nPrivateKey = A{43}=\nAddress = 10\.[\d.]+\/32, fd[0-9a-f:]+\/128\n[^]*Endpoint = 10\.83\.10\.2:51820\n/);
  // Whoever forgets to make new keys is told, and can go on.
  await dialog.getByLabel("The device's public key").fill(publicHalf(/^PrivateKey = (.*)$/m.exec(content)![1]!));
  await dialog.getByRole("button", { name: "It matches, accept the device" }).click();
  await expect(dialog.getByRole("alert")).toContainText("This key came with the QR code, and everybody knows it.");
  await dialog.getByText("Fill them in by hand").click();
  for (const label of ["Addresses", "DNS", "Public key of the gateway", "Endpoint", "Allowed IPs"]) await expect(dialog.getByText(label, { exact: true })).toBeVisible();
  await expect(dialog.getByText("10.83.10.2:51820")).toBeVisible();
  const { key } = await gateway.ask({ do: "key", id: "TV" });
  await dialog.getByLabel("The device's public key").fill(key!);
  await dialog.getByRole("button", { name: "It matches, accept the device" }).click();
  await expect(dialog.getByRole("img", { name: "QR code with the address of the page" })).toBeVisible();
  await noBarriers(owner);
  await dialog.getByRole("button", { name: "Cancel the invitation" }).click();
  await expect(owner.getByText("There is no device yet")).toBeVisible();
});

test("a revoked device is gone from the tunnel before the panel says so", async ({ owner, gateway }) => {
  await join(owner, gateway, "Laptop");
  const line = owner.getByRole("button", { name: /Laptop/ });
  await line.click();
  const side = owner.getByRole("dialog", { name: "Laptop" });
  await noBarriers(owner);
  await side.getByLabel("Name of the device").fill("Old laptop");
  await side.getByRole("button", { name: "Save the name" }).click();
  await expect(owner.getByRole("heading", { name: "Old laptop" })).toBeVisible();

  await owner.getByRole("button", { name: "Revoke access" }).click();
  const ask = owner.getByRole("dialog", { name: "Revoke “Old laptop”" });
  await expect(ask).toContainText("its key is never accepted again");
  await ask.getByRole("button", { name: "Revoke access" }).click();
  await expect(owner.getByText("Access of “Old laptop” was revoked")).toBeVisible();
  await owner.keyboard.press("Escape");
  await expect(owner.getByRole("heading", { name: "Ended" })).toBeVisible();
  await expect(owner.getByRole("button", { name: /Old laptop.*Revoked/ })).toBeVisible();
});

test("the whole way works without a mouse, and the focus comes back", async ({ owner }) => {
  await owner.getByRole("link", { name: "Devices" }).focus();
  await owner.keyboard.press("Enter");
  await expect(owner.getByRole("heading", { level: 1, name: "Devices" })).toBeVisible();
  await expect(owner.locator("main")).toBeFocused();
  await owner.keyboard.press("Tab");
  const button = owner.getByRole("button", { name: "Invite a device" });
  await expect(button).toBeFocused();
  await owner.keyboard.press("Enter");
  const dialog = owner.getByRole("dialog");
  await expect(dialog).toBeVisible();
  for (let i = 0; i < 12; i++) {
    await owner.keyboard.press("Tab");
    expect(await owner.evaluate(() => document.activeElement === document.body || document.querySelector("dialog")!.contains(document.activeElement))).toBe(true);
  }
  await owner.keyboard.press("Escape");
  await expect(dialog).toHaveCount(0);
  await expect(button).toBeFocused();
});

test("a guest is told apart from the others, with the time when its access ends", async ({ owner, gateway }) => {
  await join(owner, gateway, "Laptop");
  await join(owner, gateway, "Anna", "One day");
  const line = (name: string): ReturnType<typeof owner.getByRole> => owner.getByRole("button", { name: new RegExp(name) });
  await expect(line("Anna")).toContainText(/Home, guest until \d+ \w+,? \d\d:\d\d/);
  await expect(line("Laptop")).not.toContainText("guest");
  await line("Anna").click();
  await expect(owner.getByRole("dialog", { name: "Anna" })).toContainText(/Access ends\s*\d+ \w+/);
  await noBarriers(owner);
});

test("a device changes its key, and the old one works until the new one has answered", async ({ owner, gateway }) => {
  await join(owner, gateway, "Laptop");
  const lines = owner.getByRole("button", { name: /Laptop/ });
  await lines.click();
  await owner.getByRole("button", { name: "New key" }).click();
  const dialog = owner.getByRole("dialog", { name: "New key for “Laptop”" });
  await expect(dialog).toContainText("If somebody else may have the old key, revoke access instead.");
  await noBarriers(owner);
  await dialog.getByRole("button", { name: "Create the invitation" }).click();
  await expect(dialog).toContainText("press “New key” and paste it");
  const invite = (await dialog.getByRole("group", { name: "Invitation" }).textContent())!;
  const { key } = await gateway.ask({ do: "key", id: "another" });
  await dialog.getByLabel("The device's public key").fill(key!);
  await dialog.getByRole("button", { name: "It matches, accept the device" }).click();
  await expect(dialog.getByRole("heading", { name: "3. Confirm on the device" })).toBeVisible();
  await dialog.getByRole("button", { name: "Close" }).click();
  // Both are there: the one that works, and the one that waits.
  await expect(lines).toHaveCount(2);
  await expect(owner.getByRole("region", { name: "Active" })).toContainText("Laptop");
  await expect(owner.getByRole("region", { name: "Waiting for confirmation" })).toContainText("Home, New key");
  await gateway.ask({ do: "join", invite });
  await expect(lines).toHaveCount(1);
  await expect(owner.getByRole("region", { name: "Active" })).toContainText("Laptop");
  await expect(owner.getByRole("region", { name: "Ended" })).toHaveCount(0);
  await noBarriers(owner);
});
