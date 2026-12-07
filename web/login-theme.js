(() => {
  const key = "analyzer-theme-preference";
  const root = document.documentElement;
  try {
    root.dataset.theme = localStorage.getItem(key) === "dark" ? "dark" : "light";
  } catch {
    root.dataset.theme = "light";
  }
  document.addEventListener("DOMContentLoaded", () => {
    const toggle = document.querySelector(".account-theme");
    if (!toggle) return;
    const updateToggle = () => toggle.setAttribute("aria-pressed", String(root.dataset.theme === "dark"));
    updateToggle();
    toggle.hidden = false;
    toggle.addEventListener("click", () => {
      root.dataset.theme = root.dataset.theme === "dark" ? "light" : "dark";
      updateToggle();
      try {
        localStorage.setItem(key, root.dataset.theme);
      } catch {
        // The selected theme still works when storage is unavailable.
      }
    });
  });
})();
