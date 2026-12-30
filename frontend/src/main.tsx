import { StrictMode } from "react";
import { createRoot } from "react-dom/client";
import { App } from "./app";
import "./styles/globals.css";

async function bootstrap() {
  if (import.meta.env.DEV && window.location.search.includes("preview")) {
    const { installPreviewFixtures } = await import("./dev/preview-fixtures");
    installPreviewFixtures();
  }

  createRoot(document.getElementById("root")!).render(
    <StrictMode>
      <App />
    </StrictMode>,
  );
}

void bootstrap();
