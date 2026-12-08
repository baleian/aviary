import "@fontsource-variable/geist-mono";
import "pretendard/dist/web/variable/pretendardvariable-dynamic-subset.css";
import { StrictMode } from "react";
import { createRoot } from "react-dom/client";
import { App } from "./App.tsx";
import { Api } from "./client/api.ts";
import { web } from "./platform/web.ts";
import "./ui/tokens.css";
import "./ui/base.css";

// The example installation is no part of a build.
const reach = __EXAMPLE__
  ? (await import("./example/fetch.ts")).exampleFetch
  : fetch;

// The API is at the app's own address: what serves the app passes /v1 and
// /a2a on to it.
createRoot(document.getElementById("root")!).render(
  <StrictMode>
    <App api={new Api("", reach)} platform={web} />
  </StrictMode>,
);
