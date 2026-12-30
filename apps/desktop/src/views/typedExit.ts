/**
 * What a person types about an exit, written the way a file would have it. The
 * service reads it like any file, so it alone judges the values. Here is only
 * looked at what cannot be written into such a text at all.
 */
export type TypedField = "server" | "serverKey" | "ownKey" | "presharedKey" | "addresses" | "dns" | "networks" | "mtu" | "keepalive";
/** Everything but the two secrets, which stay in their fields. */
export type TypedValues = Record<Exclude<TypedField, "ownKey" | "presharedKey">, string>;
export type TypedKey = { privateKey: string; presharedKey: string } | { devicePublicKey: string };
export type TypedText = { format: "wireguard" | "cavevpn-exit"; text: string };

export const NO_VALUES: TypedValues = { server: "", serverKey: "", addresses: "", dns: "", networks: "0.0.0.0/0, ::/0", mtu: "", keepalive: "" };

const NEEDED: readonly TypedField[] = ["server", "serverKey", "ownKey", "addresses", "networks"];
const NUMBERS: readonly TypedField[] = ["mtu", "keepalive"];
const FIELDS: Readonly<Record<string, TypedField>> = {
  Endpoint: "server",
  PublicKey: "serverKey",
  PrivateKey: "ownKey",
  PresharedKey: "presharedKey",
  Address: "addresses",
  DNS: "dns",
  AllowedIPs: "networks",
  MTU: "mtu",
  PersistentKeepalive: "keepalive",
  endpoint: "server",
  exitPublicKey: "serverKey",
  devicePublicKey: "ownKey",
  deviceAddresses: "addresses",
  tunnelDns: "dns",
  allowedIps: "networks",
  mtu: "mtu",
  keepalive: "keepalive",
};

/** The field that a problem of the service is about. */
export const fieldOf = (name: string): TypedField | null => (Object.hasOwn(FIELDS, name) ? FIELDS[name]! : null);

/** What is missing, or would change the meaning of the text around it. */
export function unwritable(values: TypedValues, key: TypedKey): Partial<Record<TypedField, "MISSING" | "MALFORMED_LINE" | "INVALID_NUMBER">> {
  const all: Partial<Record<TypedField, string>> = { ...values, ownKey: "privateKey" in key ? key.privateKey : key.devicePublicKey, presharedKey: "presharedKey" in key ? key.presharedKey : "" };
  const wrong: ReturnType<typeof unwritable> = {};
  for (const [field, value] of Object.entries(all) as [TypedField, string][]) {
    if (!value.trim()) {
      if (NEEDED.includes(field)) wrong[field] = "MISSING";
    } else if (NUMBERS.includes(field)) {
      if (!/^\d+$/.test(value.trim())) wrong[field] = "INVALID_NUMBER";
    } else if (/[#\r\n]/.test(value.trim())) {
      wrong[field] = "MALFORMED_LINE"; // a comment would begin there, or a line of its own
    }
  }
  return wrong;
}

const list = (value: string): string[] => value.split(/[\s,]+/).filter(Boolean);

export function typedText(values: TypedValues, key: TypedKey): TypedText {
  const [mtu, keepalive] = [values.mtu.trim(), values.keepalive.trim()];
  if ("devicePublicKey" in key) {
    // This form names the key by its public half, so the private one never leaves the service.
    const text = JSON.stringify({
      schemaVersion: 1,
      role: "exit",
      endpoint: values.server.trim(),
      exitPublicKey: values.serverKey.trim(),
      devicePublicKey: key.devicePublicKey,
      deviceAddresses: list(values.addresses),
      allowedIps: list(values.networks),
      tunnelDns: list(values.dns),
      ...(mtu ? { mtu: Number(mtu) } : {}),
      ...(keepalive ? { keepalive: Number(keepalive) } : {}),
    });
    return { format: "cavevpn-exit", text };
  }
  const lines = (pairs: [string, string][]): string[] => pairs.filter(([, value]) => value).map(([name, value]) => `${name} = ${value}`);
  const text = [
    "[Interface]",
    ...lines([["PrivateKey", key.privateKey.trim()], ["Address", list(values.addresses).join(", ")], ["DNS", list(values.dns).join(", ")], ["MTU", mtu]]),
    "[Peer]",
    ...lines([["PublicKey", values.serverKey.trim()], ["PresharedKey", key.presharedKey.trim()], ["Endpoint", values.server.trim()], ["AllowedIPs", list(values.networks).join(", ")], ["PersistentKeepalive", keepalive]]),
    "",
  ].join("\n");
  return { format: "wireguard", text };
}
