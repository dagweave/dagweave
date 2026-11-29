// Applies the saved colour theme before the page paints, so a dark choice never flashes light.
(() => {
  const t = localStorage.getItem("theme");
  if (t === "light" || t === "dark") document.documentElement.dataset.theme = t;
})();
