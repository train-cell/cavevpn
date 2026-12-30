// Runs before the first picture, so that a light desktop does not see a dark flash and enlarged
// text is not small first. It has to be a file, because the content policy runs no script inside
// the page. After this the app itself keeps the look. A test compares the two.
(() => {
  const asks = (query) => matchMedia(query).matches;
  const remembered = (key) => {
    try {
      return JSON.parse(localStorage.getItem(key));
    } catch {
      // Nothing is remembered, or storage is closed. Then the system decides.
      return null;
    }
  };
  const { theme = "system", reducedMotion = "system", language = "system" } = remembered("cavevpn.look") || {};
  const root = document.documentElement;
  root.dataset.theme = theme !== "system" ? theme : asks("(prefers-contrast: more)") ? "high-contrast" : asks("(prefers-color-scheme: light)") ? "light" : "dark";
  root.dataset.motion = reducedMotion === "on" || (reducedMotion === "system" && asks("(prefers-reduced-motion: reduce)")) ? "off" : "on";
  root.lang = language !== "system" ? language : navigator.languages.some((l) => l.toLowerCase().startsWith("el")) ? "el" : "en";
  // In a browser there is no shell to ask, and the person enlarges the page there.
  const size = remembered("cavevpn.size");
  if ([125, 150, 175, 200].includes(size)) globalThis.__TAURI_INTERNALS__?.invoke("plugin:webview|set_webview_zoom", { value: size / 100 }).catch(() => undefined);
})();
