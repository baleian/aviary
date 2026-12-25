// Sets the looks that the person chose on the document before the page first
// draws, so that it does not draw in others first.
// The app sets them again once it runs, and keeps them as "aviary.settings":
// see src/shell/settings.ts.
try {
  const kept = JSON.parse(localStorage.getItem("aviary.settings") ?? "{}");
  for (const look of ["theme", "air", "font", "size"]) {
    if (typeof kept[look] === "string") {
      document.documentElement.dataset[look] = kept[look];
    }
  }
  // Until the styles are read, the page is of the scheme that it names.
  if (kept.theme === "light" || kept.theme === "dark") {
    document.querySelector('meta[name="color-scheme"]').content = kept.theme;
  }
} catch {
  // Nothing is kept, or not settings.
}
