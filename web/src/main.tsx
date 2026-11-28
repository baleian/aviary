import "@fontsource-variable/jetbrains-mono";
import "@fontsource-variable/plus-jakarta-sans";
import { QueryClientProvider } from "@tanstack/react-query";
import { StrictMode } from "react";
import { createRoot } from "react-dom/client";
import { BrowserRouter } from "react-router";
import { App } from "./App.tsx";
import sprite from "./assets/sprite.svg?raw";
import { queryClient } from "./query.ts";
import { start } from "./session/auth.ts";
import { Wait } from "./shell/Signed.tsx";
import "./styles/tokens.css";
import "./styles/base.css";
import "./styles/shell.css";
import "./styles/screens.css";
import "./styles/a2ui.css";

// The SVG symbols that the icons and the logo use.
document.body.insertAdjacentHTML("afterbegin", sprite);

const root = createRoot(document.getElementById("root")!);
root.render(<Wait />);
// Render the app once the signed-in user is known, so that its first
// requests carry the token.
void start().finally(() =>
  root.render(
    <StrictMode>
      <QueryClientProvider client={queryClient}>
        <BrowserRouter>
          <App />
        </BrowserRouter>
      </QueryClientProvider>
    </StrictMode>,
  ),
);
