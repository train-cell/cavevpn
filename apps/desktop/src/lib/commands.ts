/**
 * Commands that a person types in a terminal. Kept in one file, because other
 * parts of the project own the programs and check this list against them.
 */
export type System = "macos" | "linux" | "windows";
export const SYSTEMS: readonly System[] = ["macos", "linux", "windows"];

/** From the browser engine only, so the steps can be read without the service. */
export function systemOf(userAgent: string): System {
  if (/Windows/i.test(userAgent)) return "windows";
  return /Mac/i.test(userAgent) ? "macos" : "linux";
}

const WINDOWS = '& "$env:ProgramFiles\\Cave VPN\\cavevpn.exe"';

/** On this computer, when the app does not open. */
export const RECOVERY: Record<System, { inspect: string; restore: string }> = {
  macos: { inspect: "sudo cavevpn doctor", restore: "sudo cavevpn recover" },
  linux: { inspect: "sudo cavevpn doctor", restore: "sudo cavevpn recover" },
  windows: { inspect: `${WINDOWS} doctor`, restore: `${WINDOWS} recover` },
};

/** On an exit server. `install` runs in the folder that holds the package. */
export const EXIT_SERVER = {
  install: "sudo apt install ./cavevpn-gateway_<version>_<arch>.deb",
  init: (publicKey: string): string => `sudo cavectl exit init --device-key ${publicKey}`,
  add: (publicKey: string): string => `sudo cavectl exit add --device-key ${publicKey}`,
  confirm: "sudo cavectl exit confirm",
} as const;
