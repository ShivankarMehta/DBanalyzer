{
  const button = document.getElementById("download-app");
  const help = document.getElementById("install-app-help");
  let installPrompt;
  const standalone = matchMedia("(display-mode: standalone)");
  function updateInstallButton() {
    button.hidden = standalone.matches || navigator.standalone === true;
  }

  window.addEventListener("beforeinstallprompt", event => {
    event.preventDefault();
    installPrompt = event;
  });
  window.addEventListener("appinstalled", () => {
    installPrompt = undefined;
    button.hidden = true;
  });
  standalone.addEventListener("change", updateInstallButton);
  updateInstallButton();

  button.addEventListener("click", async () => {
    if (installPrompt) {
      const prompt = installPrompt;
      installPrompt = undefined;
      try {
        await prompt.prompt();
        const choice = await prompt.userChoice;
        if (choice.outcome === "accepted") button.hidden = true;
        return;
      } catch { /* Show manual installation help if prompting fails. */ }
    }
    help.showModal();
  });

  if ("serviceWorker" in navigator) {
    navigator.serviceWorker.register("/service-worker.js").catch(error => {
      console.warn("Database Analyzer offline page could not be enabled", error);
    });
  }
}
