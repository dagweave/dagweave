// Search and category filters on the index (kept in the URL), copy buttons, the mobile menu
// and the older-versions disclosure. No dependencies, no network.
(() => {
  const toggle = document.getElementById("menu-toggle");
  const mobile = document.getElementById("mobile-nav");
  toggle?.addEventListener("click", () => {
    const open = mobile.hasAttribute("hidden");
    mobile.toggleAttribute("hidden", !open);
    toggle.setAttribute("aria-expanded", open);
  });

  const q = document.getElementById("q");
  if (q) {
    const grid = document.getElementById("grid");
    const cards = [...grid.children];
    const filter = document.getElementById("filter");
    const cats = [...filter.querySelectorAll("[data-cat]")];
    const status = document.getElementById("status");
    const none = document.getElementById("none");
    const noneCron = document.getElementById("none-cron");
    const params = new URL(location.href).searchParams;
    let cat = params.get("cat") || "";
    const tags = new Set(params.getAll("tag"));
    q.value = params.get("q") || "";

    // Field weights: a hit in the name outranks one in the description.
    const fields = [["name", 10], ["title", 8], ["cat", 8], ["keys", 6], ["tags", 5], ["params", 4], ["images", 3], ["desc", 1]];
    // Name, title, category and tags also match on a stem, so "notify" finds Notifications first.
    const stemmed = new Set(["name", "title", "cat", "tags"]);
    const squash = (s) => s.replace(/[^a-z0-9]/g, "");
    const stem = (w) => (w.length > 5 ? w.replace(/(ing|ed|es|s|y|e)$/, "") : w);
    const score = (c, words) => {
      let total = 0;
      for (const w of words) {
        let best = 0;
        for (const [f, weight] of fields) {
          const v = c.dataset[f].toLowerCase();
          for (const t of stemmed.has(f) ? [w, stem(w)] : [w]) {
            if (!v.includes(t)) continue;
            const exact = v === t || v.split(/[\s-]+/).includes(t);
            best = Math.max(best, weight * (exact ? 3 : v.startsWith(t) ? 2 : 1));
          }
        }
        // "backup" finds "Back up", and "notify" finds "Notifications".
        if (!best && !c.dataset.search.includes(w) && !c.dataset.squash.includes(squash(w)) && !c.dataset.search.includes(stem(w))) return 0;
        total += best || 1;
      }
      return total;
    };

    const tagChips = new Map();
    const tagChip = (t) => {
      let b = tagChips.get(t);
      if (!b) {
        b = document.createElement("button");
        b.type = "button";
        b.className = "chip";
        b.setAttribute("aria-pressed", "true");
        b.setAttribute("aria-label", "Remove tag filter");
        b.append("tag: " + t + " ");
        const x = document.createElement("span");
        x.setAttribute("aria-hidden", "true");
        x.textContent = "\u00d7";
        b.append(x);
        b.addEventListener("click", () => { tags.delete(t); apply(); });
        tagChips.set(t, b);
      }
      return b;
    };

    let timer;
    const announce = (text) => { clearTimeout(timer); timer = setTimeout(() => (status.textContent = text), 400); };
    const matches = (c, words, withCat) =>
      (!withCat || !cat || c.dataset.cat === cat) && [...tags].every((t) => c.dataset.tags.includes(" " + t + " ")) && (!words.length || score(c, words) > 0);

    const apply = () => {
      const words = q.value.toLowerCase().split(/\s+/).filter(Boolean);
      const hits = [];
      for (const c of cards) {
        const s = matches(c, words, true) ? (words.length ? score(c, words) : 1) : 0;
        c.hidden = !s;
        if (s) hits.push([c, s]);
      }
      hits.sort((a, b) => (words.length ? b[1] - a[1] : 0) || a[0].dataset.order - b[0].dataset.order);
      for (const [c] of hits) grid.append(c);
      for (const b of cats) {
        const on = b.dataset.cat === cat;
        b.setAttribute("aria-pressed", on);
        // A category that would match nothing under the other filters is not offered.
        b.disabled = !on && !!b.dataset.cat && !cards.some((c) => c.dataset.cat === b.dataset.cat && matches(c, words, false));
      }
      for (const t of tags) filter.append(tagChip(t));
      for (const [t, b] of tagChips) if (!tags.has(t)) { b.remove(); tagChips.delete(t); }
      const active = words.length || cat || tags.size;
      announce(active ? (hits.length ? hits.length + " matching" : "No templates match") : "");
      none.hidden = hits.length > 0;
      noneCron.hidden = !words.some((w) => /^(cron|schedul)/.test(w));
      const u = new URL(location.href);
      u.search = "";
      if (q.value) u.searchParams.set("q", q.value);
      if (cat) u.searchParams.set("cat", cat);
      for (const t of [...tags].sort()) u.searchParams.append("tag", t);
      history.replaceState(null, "", u);
    };
    q.addEventListener("input", apply);
    for (const b of cats) b.addEventListener("click", () => { cat = b.dataset.cat; apply(); });
    document.getElementById("clear").addEventListener("click", () => { q.value = ""; cat = ""; tags.clear(); apply(); q.focus(); });
    addEventListener("keydown", (e) => {
      const typing = /^(INPUT|TEXTAREA|SELECT)$/.test(document.activeElement.tagName);
      if ((e.key === "/" && !typing) || (e.key.toLowerCase() === "k" && (e.ctrlKey || e.metaKey))) { e.preventDefault(); q.focus(); q.select(); }
      if (e.key === "Escape" && document.activeElement === q) { q.value = ""; apply(); }
    });
    apply();
  } else {
    // Off the index, / and Ctrl+K go to the index search.
    addEventListener("keydown", (e) => {
      const typing = /^(INPUT|TEXTAREA|SELECT)$/.test(document.activeElement.tagName);
      const root = document.querySelector(".site-name").getAttribute("href");
      if ((e.key === "/" && !typing) || (e.key.toLowerCase() === "k" && (e.ctrlKey || e.metaKey))) { e.preventDefault(); location.href = root; }
    });
  }

  // A link to a version inside the closed "Older versions" disclosure opens it.
  const openTarget = () => {
    const t = location.hash.length > 1 && document.getElementById(decodeURIComponent(location.hash.slice(1)));
    const d = t && t.closest("details");
    if (d && !d.open) { d.open = true; t.scrollIntoView(); }
  };
  addEventListener("hashchange", openTarget);
  openTarget();

  const live = document.getElementById("copy-status");
  document.addEventListener("click", async (e) => {
    const b = e.target.closest("button.copy");
    if (!b) return;
    const pre = b.hasAttribute("data-copy-pre") ? b.closest(".code-block").querySelector("pre") : null;
    try {
      await navigator.clipboard.writeText(pre ? pre.textContent : b.dataset.copy);
    } catch {
      if (pre) {
        getSelection().selectAllChildren(pre);
        live.textContent = "Press Ctrl+C to copy";
      } else live.textContent = "Copy failed";
      return;
    }
    const was = b.textContent;
    b.textContent = "Copied";
    live.textContent = "Copied";
    setTimeout(() => { b.textContent = was; live.textContent = ""; }, 1500);
  });
})();
