// Search and filters on the index (kept in the URL), tabs on item pages (kept in
// the hash), copy buttons and the theme switch. No dependencies, no network.
(() => {
  const root = document.documentElement;
  const theme = document.getElementById("theme");
  if (theme) {
    theme.addEventListener("click", () => {
      const dark = root.dataset.theme ? root.dataset.theme === "dark" : matchMedia("(prefers-color-scheme: dark)").matches;
      const next = dark ? "light" : "dark";
      root.dataset.theme = next;
      localStorage.setItem("theme", next);
    });
  }

  const q = document.getElementById("q");
  if (q) {
    const cards = [...document.querySelectorAll(".card")];
    const grid = document.getElementById("grid");
    const cats = [...document.querySelectorAll(".cat")];
    const chips = [...document.querySelectorAll(".chip[data-tag]")];
    const count = document.getElementById("count");
    const none = document.getElementById("none");
    const params = new URL(location.href).searchParams;
    let cat = params.get("cat") || "";
    const tags = new Set(params.getAll("tag"));
    q.value = params.get("q") || "";

    // Field weights: a hit in the name outranks one in the description.
    const fields = [["name", 10], ["title", 8], ["tags", 5], ["params", 4], ["images", 3], ["desc", 1]];
    const score = (c, words) => {
      let total = 0;
      for (const w of words) {
        let best = 0;
        for (const [f, weight] of fields) {
          const v = c.dataset[f];
          if (!v.includes(w)) continue;
          const exact = v === w || v.split(/[\s-]+/).includes(w);
          best = Math.max(best, weight * (exact ? 3 : v.startsWith(w) ? 2 : 1));
        }
        if (!best && !c.dataset.search.includes(w)) return 0;
        total += best || 1;
      }
      return total;
    };

    const apply = () => {
      const words = q.value.toLowerCase().split(/\s+/).filter(Boolean);
      const hits = [];
      for (const c of cards) {
        const ok = (!cat || c.dataset.cat === cat) && [...tags].every((t) => c.dataset.tags.includes(" " + t + " "));
        const s = ok ? (words.length ? score(c, words) : 1) : 0;
        c.hidden = !s;
        if (s) hits.push([c, s]);
      }
      hits.sort((a, b) => (words.length ? b[1] - a[1] : 0) || a[0].dataset.order - b[0].dataset.order);
      for (const [c] of hits) grid.append(c);
      for (const b of cats) {
        const on = b.dataset.cat === cat;
        b.classList.toggle("on", on);
        b.setAttribute("aria-pressed", on);
      }
      for (const b of chips) b.setAttribute("aria-pressed", tags.has(b.dataset.tag));
      count.textContent = hits.length + (hits.length === 1 ? " template" : " templates");
      none.hidden = hits.length > 0;
      const u = new URL(location.href);
      u.search = "";
      if (q.value) u.searchParams.set("q", q.value);
      if (cat) u.searchParams.set("cat", cat);
      for (const t of [...tags].sort()) u.searchParams.append("tag", t);
      history.replaceState(null, "", u);
    };
    q.addEventListener("input", apply);
    for (const b of cats) b.addEventListener("click", () => { cat = b.dataset.cat; apply(); });
    for (const b of chips) b.addEventListener("click", () => { tags.has(b.dataset.tag) ? tags.delete(b.dataset.tag) : tags.add(b.dataset.tag); apply(); });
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
      const root = document.querySelector(".brand").getAttribute("href");
      if ((e.key === "/" && !typing) || (e.key.toLowerCase() === "k" && (e.ctrlKey || e.metaKey))) { e.preventDefault(); location.href = root; }
    });
  }

  const tabs = [...document.querySelectorAll("[role=tab]")];
  if (tabs.length) {
    // fromHash passes keep, so a page opened without a hash gets none. Chrome scrolls to and
    // focuses the fragment after load, which would skip past the title.
    const show = (t, focus, keep) => {
      for (const o of tabs) {
        const on = o === t;
        o.setAttribute("aria-selected", on);
        o.tabIndex = on ? 0 : -1;
        document.getElementById(o.getAttribute("aria-controls")).hidden = !on;
      }
      if (focus) t.focus();
      if (!keep && location.hash !== "#" + t.dataset.tab) history.replaceState(null, "", "#" + t.dataset.tab);
    };
    const fromHash = () => {
      const id = location.hash.slice(1);
      const v = id.match(/^v\d/) ? tabs.find((t) => t.dataset.tab === "versions") : tabs.find((t) => t.dataset.tab === id);
      show(v || tabs[0], false, true);
      if (id.match(/^v\d/)) document.getElementById(id)?.scrollIntoView();
    };
    tabs.forEach((t, i) => {
      t.addEventListener("click", () => show(t));
      t.addEventListener("keydown", (e) => {
        const step = { ArrowRight: 1, ArrowLeft: -1 }[e.key];
        if (step) { e.preventDefault(); show(tabs[(i + step + tabs.length) % tabs.length], true); }
        if (e.key === "Home") { e.preventDefault(); show(tabs[0], true); }
        if (e.key === "End") { e.preventDefault(); show(tabs[tabs.length - 1], true); }
      });
    });
    addEventListener("hashchange", fromHash);
    fromHash();
  }

  for (const pre of document.querySelectorAll("pre.copy")) {
    const b = document.createElement("button");
    b.type = "button";
    b.className = "copybtn";
    b.textContent = "Copy";
    b.setAttribute("aria-label", "Copy to clipboard");
    b.addEventListener("click", async () => {
      await navigator.clipboard.writeText(pre.querySelector("code").textContent);
      b.textContent = "Copied";
      setTimeout(() => (b.textContent = "Copy"), 1500);
    });
    const wrap = document.createElement("div");
    wrap.className = "codewrap";
    pre.replaceWith(wrap);
    wrap.append(pre, b);
  }
})();
