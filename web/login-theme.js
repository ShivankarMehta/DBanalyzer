(() => {
  const key = "analyzer-theme-preference";
  const root = document.documentElement;
  const colorScheme = document.querySelector('meta[name="color-scheme"]');
  try {
    root.dataset.theme = localStorage.getItem(key) === "light" ? "light" : "dark";
  } catch {
    root.dataset.theme = "dark";
  }
  if (colorScheme) colorScheme.content = root.dataset.theme;
  document.addEventListener("DOMContentLoaded", () => {
    const passwordForm = document.querySelector(".account-password-form");
    const submit = passwordForm?.querySelector("button[type=submit]");
    if (submit) {
      const label = submit.textContent;
      passwordForm.addEventListener("submit", () => {
        submit.disabled = true;
        submit.textContent = submit.dataset.pendingLabel;
      });
      window.addEventListener("pageshow", () => {
        submit.disabled = false;
        submit.textContent = label;
      });
    }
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
