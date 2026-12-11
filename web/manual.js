(() => {
  const search = document.getElementById("manual-search");
  const status = document.getElementById("manual-search-status");
  const empty = document.getElementById("manual-empty");
  const contents = document.getElementById("manual-contents");
  const chapters = Array.from(document.querySelectorAll(".manual-chapter"), chapter => ({
    chapter,
    guides: Array.from(chapter.querySelectorAll(".manual-tool"), guide => ({
      guide,
      text: guide.textContent.toLowerCase(),
    })),
  }));

  function filterGuides() {
    const words = search.value.toLowerCase().trim().split(/\s+/).filter(Boolean);
    let count = 0;
    for (const { chapter, guides } of chapters) {
      let visible = 0;
      for (const { guide, text } of guides) {
        const matches = words.every(word => text.includes(word));
        guide.hidden = !matches;
        if (matches) visible++;
      }
      chapter.hidden = visible === 0;
      count += visible;
    }
    status.textContent = words.length ? `${count} ${count === 1 ? "guide" : "guides"} found` : "";
    empty.hidden = count > 0;
  }

  function revealDestination(hash) {
    const target = document.getElementById(hash.slice(1));
    if (!target?.closest("[hidden]") || !search.value) return;
    search.value = "";
    filterGuides();
    target.scrollIntoView();
  }

  search.addEventListener("input", filterGuides);
  contents.addEventListener("click", event => {
    const link = event.target.closest("a[href^='#']");
    if (link) revealDestination(link.hash);
  });
  window.addEventListener("hashchange", () => revealDestination(location.hash));
  if (matchMedia("(max-width: 760px)").matches) contents.open = false;
  document.getElementById("manual-search-panel").hidden = false;
  filterGuides();
})();
