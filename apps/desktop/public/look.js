// Runs before the first picture, so that a light desktop does not see a dark flash. It has to be
// a file, because the content policy runs no script inside the page. After this the app itself
// keeps the look. A test compares the two.
(() => {
  const asks = (query) => matchMedia(query).matches;
  let look = {};
  try {
    look = JSON.parse(localStorage.getItem("cavevpn.look")) || {};
  } catch {
    // Nothing is remembered, or storage is closed. Then the system decides.
  }
  const { theme = "system", reducedMotion = "system", language = "system" } = look;
  const root = document.documentElement;
  root.dataset.theme = theme !== "system" ? theme : asks("(prefers-contrast: more)") ? "high-contrast" : asks("(prefers-color-scheme: light)") ? "light" : "dark";
  root.dataset.motion = reducedMotion === "on" || (reducedMotion === "system" && asks("(prefers-reduced-motion: reduce)")) ? "off" : "on";
  root.lang = language !== "system" ? language : navigator.languages.some((l) => l.toLowerCase().startsWith("el")) ? "el" : "en";
})();
