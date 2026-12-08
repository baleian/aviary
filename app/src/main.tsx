import "@fontsource-variable/geist-mono";
import "pretendard/dist/web/variable/pretendardvariable-dynamic-subset.css";
import { StrictMode } from "react";
import { createRoot } from "react-dom/client";
import { App } from "./App.tsx";
import { web } from "./platform/web.ts";
import "./ui/tokens.css";
import "./ui/base.css";

// The example installation is no part of a build.
const platform = __EXAMPLE__
  ? (await import("./example/platform.ts")).onExample(web)
  : web;

createRoot(document.getElementById("root")!).render(
  <StrictMode>
    <App platform={platform} />
  </StrictMode>,
);
