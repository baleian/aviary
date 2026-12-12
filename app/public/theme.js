// Sets the theme and the typeface that the person chose on the document
// before the page first draws, so that it does not draw in others first.
// The app sets them again once it runs, and keeps them as "aviary.settings":
// see src/shell/settings.ts.
try {
  const kept = JSON.parse(localStorage.getItem("aviary.settings") ?? "{}");
  if (typeof kept.theme === "string") {
    document.documentElement.dataset.theme = kept.theme;
  }
  if (typeof kept.font === "string") {
    document.documentElement.dataset.font = kept.font;
  }
  // Until the styles are read, the page is of the scheme that it names.
  if (kept.theme === "light" || kept.theme === "dark") {
    document.querySelector('meta[name="color-scheme"]').content = kept.theme;
  }
} catch {
  // Nothing is kept, or not settings.
}
