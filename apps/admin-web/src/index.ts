/**
 * The same panel inside the desktop app. The app signs in, and its service
 * holds the session. Its styles are in "@cavevpn/admin-web/styles.css".
 */
export { AdminPanel, type AdminPanelProps } from "./shell/Panel";
export { appTransport, type AppRequest } from "./api/app";
export type { Transport } from "./api/client";
export type { OwnKey } from "./shell/context";
