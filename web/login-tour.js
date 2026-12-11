(() => {
  const slide = document.getElementById("account-tour-slide");
  let image = document.getElementById("account-tour-image");
  const status = document.getElementById("account-tour-status");
  const dots = document.getElementById("account-tour-dots");
  const previous = document.getElementById("account-tour-previous");
  const next = document.getElementById("account-tour-next");
  const rotation = document.getElementById("account-tour-rotation");
  const open = document.getElementById("account-tour-open");
  const dialog = document.getElementById("account-tour-dialog");
  const showcase = document.querySelector(".account-showcase");
  const desktop = showcase.parentElement;
  const mobile = window.matchMedia("(width < 721px)");
  const reducedMotion = window.matchMedia("(prefers-reduced-motion: reduce)");
  const chapters = [
    "Workspace overview", "Workspaces", "Database connections", "Schema explorer",
    "SQL runner and database groups", "Data transfer", "Database advisor", "Document analyzer",
    "Report builder", "Share data", "Dashboards", "Terms and metrics", "Data quality",
    "Health and analysis", "AI settings and context", "Database assistant", "Scale benchmark",
    "Demo report and chart", "Table details and rows", "SQL query results", "Notifications", "Workspace search",
    "Review the results", "Ground answers in documents",
  ];
  const featureImages = {
    "Review the results": "/ai-query-tour.webp",
    "Ground answers in documents": "/ai-context-tour.webp",
  };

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
    incoming.src = featureImages[title] ?? `/tour/${String(position).padStart(2, "0")}.webp`;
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
      duration: 500,
      easing: "ease-in-out",
      fill: "forwards",
    });
    fade.finished.then(() => outgoing.remove(), () => outgoing.remove());
  };
  const show = (requested) => {
    dotButtons[index].removeAttribute("aria-current");
    dotButtons[index].tabIndex = -1;
    index = (requested + chapters.length) % chapters.length;
    dotButtons[index].setAttribute("aria-current", "true");
    dotButtons[index].tabIndex = 0;
    const stripBounds = dots.getBoundingClientRect();
    const dotBounds = dotButtons[index].getBoundingClientRect();
    if (dotBounds.left < stripBounds.left || dotBounds.right > stripBounds.right) {
      dots.scrollBy({ left: (dotBounds.left + dotBounds.right - stripBounds.left - stripBounds.right) / 2 });
    }
    const title = chapters[index];
    const position = `${index + 1} / ${chapters.length}`;
    slide.setAttribute("aria-label", `${title}, ${position}`);
    void swapImage(index, title);
    status.querySelector("strong").textContent = title;
    status.querySelector("span").textContent = position;
    schedule();
  };
  const setRotation = enabled => {
    rotating = enabled;
    rotation.textContent = enabled ? "Pause" : "Play";
    rotation.setAttribute("aria-label", enabled ? "Pause automatic rotation" : "Start automatic rotation");
    status.setAttribute("aria-live", enabled ? "off" : "polite");
    schedule();
  };
  const dotButtons = chapters.map((label, position) => {
    const button = document.createElement("button");
    button.type = "button";
    button.setAttribute("aria-label", `Slide ${position + 1}: ${label}`);
    button.title = label;
    button.tabIndex = position === index ? 0 : -1;
    if (position === index) button.setAttribute("aria-current", "true");
    button.addEventListener("click", () => show(position));
    dots.append(button);
    return button;
  });
  dots.hidden = false;
  dots.addEventListener("keydown", event => {
    const focused = dotButtons.indexOf(event.target);
    if (focused < 0) return;
    const destination = { ArrowLeft: focused - 1, ArrowRight: focused + 1, Home: 0, End: chapters.length - 1 }[event.key];
    if (destination === undefined) return;
    event.preventDefault();
    show(destination);
    dotButtons[index].focus();
  });
  previous.parentElement.hidden = false;
  previous.addEventListener("click", () => show(index - 1));
  next.addEventListener("click", () => show(index + 1));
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
