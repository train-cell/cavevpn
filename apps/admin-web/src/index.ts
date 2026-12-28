/**
 * The same panel inside the desktop app:
 *
 *   <AdminPanel transport={appTransport((ask) => agent.call("gatewayAdmin.request", { sessionId, ...ask }))} lang={lang} />
 *
 * Its styles are in "@cavevpn/admin-web/styles.css".
 */
export { AdminPanel, type AdminPanelProps } from "./shell/Panel";
export { appTransport, type AppRequest } from "./api/app";
export type { Transport } from "./api/client";
