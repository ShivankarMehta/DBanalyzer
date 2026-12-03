(() => {
  const slide = document.getElementById("account-tour-slide");
  let image = document.getElementById("account-tour-image");
  const status = document.getElementById("account-tour-status");
  const chapter = document.getElementById("account-tour-chapter");
  const previous = document.getElementById("account-tour-previous");
  const next = document.getElementById("account-tour-next");
  const rotation = document.getElementById("account-tour-rotation");
  const open = document.getElementById("account-tour-open");
  const dialog = document.getElementById("account-tour-dialog");
  const showcase = document.querySelector(".account-showcase");
  const desktop = showcase.parentElement;
  const mobile = window.matchMedia("(max-width: 720px)");
  const reducedMotion = window.matchMedia("(prefers-reduced-motion: reduce)");
  const chapters = [
    "Workspace overview", "Workspaces", "Database connections", "Schema explorer",
    "SQL runner and database groups", "Data transfer", "Database advisor", "Document analyzer",
    "Report builder", "Share data", "Dashboards", "Terms and metrics", "Data quality",
    "Health and analysis", "AI settings and context", "Database assistant", "Scale benchmark",
    "Demo report and chart", "Table details and rows", "SQL query results", "Notifications", "Workspace search",
  ];

  let index = 0;
  let rotating = !reducedMotion.matches;
  let timer;
  const rotationInterval = 4200;
  let transitionVersion = 0;

  const schedule = () => {
    window.clearTimeout(timer);
    if (!rotating || document.hidden || (mobile.matches && !dialog.open)) return;
    timer = window.setTimeout(() => show(index + 1), rotationInterval);
  };
  const swapImage = async (position, title) => {
    const version = ++transitionVersion;
    const incoming = new Image(image.naturalWidth || 1259, image.naturalHeight || 794);
    incoming.alt = `Database Analyzer screen showing ${title.toLowerCase()}`;
    incoming.src = `/tour/${String(position).padStart(2, "0")}.jpg`;
    try {
      await incoming.decode();
    } catch {
      return;
    }
    if (version !== transitionVersion) return;

    slide.querySelector(".account-tour-outgoing")?.remove();
    const outgoing = image;
    outgoing.removeAttribute("id");
    incoming.id = "account-tour-image";
    image = incoming;
    if (reducedMotion.matches) {
      outgoing.replaceWith(incoming);
      return;
    }
    outgoing.alt = "";
    outgoing.setAttribute("aria-hidden", "true");
    outgoing.classList.add("account-tour-outgoing");
    outgoing.before(incoming);
    const fade = outgoing.animate([{ opacity: 1 }, { opacity: 0 }], {
      duration: 440,
      easing: "ease-in-out",
      fill: "forwards",
    });
    fade.finished.then(() => outgoing.remove(), () => outgoing.remove());
  };
  const show = (requested) => {
    index = (requested + chapters.length) % chapters.length;
    const title = chapters[index];
    const position = `${index + 1} / ${chapters.length}`;
    slide.setAttribute("aria-label", `${title}, ${position}`);
    void swapImage(index, title);
    status.querySelector("strong").textContent = title;
    status.querySelector("span").textContent = position;
    chapter.selectedIndex = index;
    schedule();
  };
  const setRotation = enabled => {
    rotating = enabled;
    rotation.textContent = enabled ? "Pause" : "Play";
    rotation.setAttribute("aria-label", enabled ? "Pause automatic rotation" : "Start automatic rotation");
    status.setAttribute("aria-live", enabled ? "off" : "polite");
    schedule();
  };
  chapters.forEach((label, position) => chapter.add(new Option(label, String(position))));
  chapter.closest("label").hidden = false;
  previous.parentElement.hidden = false;
  previous.addEventListener("click", () => show(index - 1));
  next.addEventListener("click", () => show(index + 1));
  chapter.addEventListener("change", () => show(Number(chapter.value)));
  rotation.addEventListener("click", () => setRotation(!rotating));
  const syncTour = () => {
    open.hidden = !mobile.matches;
    if (!mobile.matches && dialog.open) dialog.close();
    schedule();
  };
  open.addEventListener("click", () => {
    dialog.append(showcase);
    dialog.showModal();
    schedule();
  });
  dialog.addEventListener("close", () => {
    desktop.append(showcase);
    if (!open.hidden) open.focus();
    schedule();
  });
  mobile.addEventListener("change", syncTour);
  reducedMotion.addEventListener("change", event => {
    if (event.matches) setRotation(false);
  });
  document.addEventListener("visibilitychange", schedule);
  setRotation(rotating);
  syncTour();
})();
