import { useCallback, useEffect, useId, useMemo, useRef, type ReactElement, type RefObject } from "react";
import { X } from "lucide-react";
import { AdminPanel, appTransport, type OwnKey } from "@cavevpn/admin-web";
import "@cavevpn/admin-web/styles.css";
import type { ApiError, GatewayBinding } from "@cavevpn/contracts";
import { IconButton, errorText } from "@cavevpn/ui";
import { reload, useAgent, useApp, useLang, useText } from "../app";
import { toApiError } from "../bridge/errors";
import { clock } from "../lib/clock";
import { texts } from "../lib/text";
import { endedItself, ends, isOver, sendGateway } from "../state/gatewayAdmin";
import "../styles/gateway.css";

const T = texts({
  window: ["Διαχείριση πύλης «{name}»", "Administration of the gateway “{name}”"],
  close: ["Κλείσιμο", "Close"],
});

interface Props {
  sessionId: string;
  binding: GatewayBinding;
  /** Where the keyboard goes when the window closes. */
  home: RefObject<HTMLElement | null>;
  onClose: () => void;
  /** The session is over, by itself or by the person. */
  onEnd: (why?: "over" | ApiError | null) => void;
}

/** The panel of the gateway itself. It gets the answers of the gateway and never the session behind them. */
function Panel({ sessionId, binding, onEnd: over }: Pick<Props, "sessionId" | "binding" | "onEnd">): ReactElement {
  const app = useApp();
  const lang = useLang();
  const own = binding.deviceFingerprint;
  // The panel keeps the first transport, and this computer may get a new key meanwhile.
  const ownNow = useRef(own);
  ownNow.current = own;
  const shut = useCallback(() => void app.agent.bridge.call("gatewayAdmin.close", { sessionId }).catch(() => undefined), [app, sessionId]);
  const transport = useMemo(
    () =>
      appTransport(async (request) => {
        try {
          const reply = await sendGateway(app.agent, sessionId, request);
          if (endedItself(request, reply, ownNow.current)) {
            over();
            shut();
            reload(app, "gateway");
          }
          return reply;
        } catch (cause) {
          const error = toApiError(cause);
          if (ends(error)) {
            over(isOver(error) ? "over" : error);
            shut();
          }
          throw cause;
        }
      }),
    [app, sessionId, over, shut],
  );
  const onEnd = useCallback(
    (how: "ended" | "left") => {
      over(how === "ended" ? "over" : null);
      shut();
    },
    [over, shut],
  );
  const now = useCallback(() => clock().now(), []);
  // Its route is enough. What the connection does right now does not matter here.
  const inUse = useAgent((s) => s.snapshot?.desired === "HOME_GATEWAY" || s.snapshot?.desired === "GATEWAY_EXIT");
  const { gatewayId, gatewayFingerprint, label } = binding;
  const ownKey = useMemo<OwnKey>(
    () => ({
      inUse,
      change: async (invite, approve) => {
        let refused: unknown = null; // by the gateway, and the panel has its own words for that
        try {
          const next = await app.agent.bridge.call("gateway.enroll", { invite, label });
          await approve(next.devicePublicKey, next.deviceFingerprint).catch((cause: unknown) => {
            refused = cause;
            throw cause;
          });
          await app.agent.bridge.call("gateway.confirm", { gatewayId, gatewayFingerprint });
        } catch (cause) {
          if (refused) throw cause;
          return errorText(toApiError(cause), lang);
        } finally {
          reload(app, "gateway", "exits");
        }
        return null;
      },
    }),
    [app, inUse, gatewayId, gatewayFingerprint, label, lang],
  );
  return <AdminPanel transport={transport} lang={lang} now={now} self={own} own={ownKey} onEnd={onEnd} />;
}

/** Fills the window of the app. Closing it ends neither the session nor a change that waits. */
export default function GatewayWindow({ sessionId, binding, home, onClose, onEnd }: Props): ReactElement {
  const t = useText(T);
  const dialog = useRef<HTMLDialogElement>(null);
  const heading = useId();
  // Escape closes the innermost thing. A drawer and a menu take the key, and the browser offers it to this dialog all the same.
  const taken = useRef(false);
  useEffect(() => {
    const it = dialog.current;
    it?.showModal();
    it?.querySelector<HTMLElement>("h2")?.focus();
    return () => {
      it?.close();
      home.current?.focus();
    };
  }, [home]);
  return (
    <dialog
      ref={dialog}
      className="cv-modal gateway-window"
      aria-labelledby={heading}
      onKeyDownCapture={(event) => (taken.current = event.key === "Escape" && (event.target as Element).closest(".cv-drawer, .cv-menu") !== null)}
      onCancel={(event) => {
        if (event.target !== event.currentTarget) return;
        event.preventDefault();
        if (!taken.current) onClose();
        taken.current = false;
      }}
    >
      <div className="gateway-window__head">
        <h2 id={heading} tabIndex={-1}>
          {t("window", { name: binding.label })}
        </h2>
        <IconButton label={t("close")} side="left" icon={<X size={20} aria-hidden="true" />} onClick={onClose} />
      </div>
      <div className="gateway-window__body">
        <Panel sessionId={sessionId} binding={binding} onEnd={onEnd} />
      </div>
    </dialog>
  );
}
