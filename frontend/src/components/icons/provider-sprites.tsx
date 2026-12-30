import type { ReactNode } from "react";
import {
  type KnownProviderBrand,
  PROVIDER_BRAND_META,
  type ProviderBrand,
  SUPPORTED_PROVIDER_BRANDS,
} from "@/lib/provider-meta";

/**
 * Local zero-dependency monochrome vector glyph table for 16 AI model & cloud providers.
 * All paths inherit `currentColor` on a 24x24 grid so symbols render crisply in both themes.
 */
function renderKnownBrandPaths(brand: KnownProviderBrand): ReactNode {
  switch (brand) {
    case "openai":
      return (
        <>
          <path
            d="M12 3.3a4.4 4.4 0 0 1 4.1 2.75l.22.53a4.4 4.4 0 0 1 3.68 6.1l-.27.49a4.4 4.4 0 0 1-3.82 5.95l-.56.04a4.4 4.4 0 0 1-7.24.04l-.56-.04a4.4 4.4 0 0 1-3.78-5.93l-.27-.49a4.4 4.4 0 0 1 3.68-6.1l.22-.53A4.4 4.4 0 0 1 12 3.3Z"
            stroke="currentColor"
            strokeWidth="1.75"
            strokeLinejoin="round"
          />
          <polygon
            points="12,7.8 15.6,9.9 15.6,14.1 12,16.2 8.4,14.1 8.4,9.9"
            stroke="currentColor"
            strokeWidth="1.65"
            strokeLinejoin="round"
          />
        </>
      );
    case "anthropic":
      return (
        <>
          <path
            d="M14.1 4.5h2.55L21 19.5h-2.55L14.1 4.5Z"
            fill="currentColor"
          />
          <path
            d="M7.35 4.5h2.7L14.4 19.5h-2.55l-.9-3.25H6.4l-.9 3.25H3L7.35 4.5Zm-.3 9.45h3.25L8.7 8.15 7.05 13.95Z"
            fill="currentColor"
          />
        </>
      );
    case "google":
      return (
        <path
          d="M12 2.6C12 8.1 15.9 12 21.4 12 15.9 12 12 15.9 12 21.4 12 15.9 8.1 12 2.6 12 8.1 12 12 8.1 12 2.6Z"
          fill="currentColor"
        />
      );
    case "xai":
      return (
        <>
          <path d="M4.5 4.5h3.8l11.2 15h-3.8L4.5 4.5Z" fill="currentColor" />
          <path
            d="M19.2 4.5 13.4 11m-2.8 3.1L4.8 19.5"
            stroke="currentColor"
            strokeWidth="2.15"
            strokeLinecap="round"
          />
        </>
      );
    case "deepseek":
      return (
        <>
          <path
            d="M4.2 13.6c0-4.7 3.8-8.1 8.6-8.1 3.7 0 6.5 2.1 7.2 5.2-1.7-.7-3.4-.5-4.8.5 1.1 1.7.7 4.2-1.1 5.6-1.9 1.5-4.9 1.7-7.4.5l-2.5 1.4.9-2.8c-.6-.7-.9-1.5-.9-2.3Z"
            stroke="currentColor"
            strokeWidth="1.8"
            strokeLinejoin="round"
          />
          <circle cx="13.8" cy="9.8" r="1.15" fill="currentColor" />
        </>
      );
    case "qwen":
      return (
        <>
          <polygon
            points="12,3.4 19.4,7.7 19.4,16.3 12,20.6 4.6,16.3 4.6,7.7"
            stroke="currentColor"
            strokeWidth="1.8"
            strokeLinejoin="round"
          />
          <circle cx="12" cy="11.6" r="3.4" stroke="currentColor" strokeWidth="1.75" />
          <path
            d="m14.2 14 2.4 2.4"
            stroke="currentColor"
            strokeWidth="1.85"
            strokeLinecap="round"
          />
        </>
      );
    case "kimi":
      return (
        <>
          <path
            d="M16.6 15.8A6.9 6.9 0 0 1 8.2 7.4a7.2 7.2 0 1 0 8.4 8.4Z"
            stroke="currentColor"
            strokeWidth="1.85"
            strokeLinejoin="round"
          />
          <path
            d="M16.5 4.2c0 1.8 1.3 3.1 3.1 3.1-1.8 0-3.1 1.3-3.1 3.1 0-1.8-1.3-3.1-3.1-3.1 1.8 0 3.1-1.3 3.1-3.1Z"
            fill="currentColor"
          />
        </>
      );
    case "glm":
      return (
        <>
          <polygon
            points="12,3.5 19.5,12 12,20.5 4.5,12"
            stroke="currentColor"
            strokeWidth="1.75"
            strokeLinejoin="round"
          />
          <path
            d="M8.7 12h6.6M12 8.7v6.6"
            stroke="currentColor"
            strokeWidth="1.75"
            strokeLinecap="round"
          />
          <circle cx="12" cy="12" r="2.1" fill="currentColor" />
        </>
      );
    case "mistral":
      return (
        <path
          d="M4 5h3.6v3.6H4V5Zm12.4 0H20v3.6h-3.6V5ZM4 9.8h7.2v3.6H4V9.8Zm8.8 0H20v3.6h-7.2V9.8Zm-2.4 4.8h3.2v3.4h-3.2v-3.4ZM4 14.6h3.6V19H4v-4.4Zm12.4 0H20V19h-3.6v-4.4Z"
          fill="currentColor"
        />
      );
    case "meta":
      return (
        <path
          d="M7.2 8.2c-2.2 0-3.9 1.8-3.9 4.1s1.6 3.9 3.6 3.9c2.1 0 3.7-1.9 5.1-4.2 1.4-2.3 3-3.8 4.9-3.8 2.1 0 3.8 1.7 3.8 4s-1.6 4-3.7 4c-2 0-3.5-1.5-5-3.9"
          stroke="currentColor"
          strokeWidth="1.95"
          strokeLinecap="round"
          strokeLinejoin="round"
        />
      );
    case "copilot":
      return (
        <>
          <path
            d="M4.5 11.4a7.5 7.5 0 0 1 15 0v2.8a3.8 3.8 0 0 1-3.8 3.8H8.3a3.8 3.8 0 0 1-3.8-3.8v-2.8Z"
            stroke="currentColor"
            strokeWidth="1.75"
            strokeLinejoin="round"
          />
          <rect
            x="7.2"
            y="10.2"
            width="9.6"
            height="4.4"
            rx="2.2"
            stroke="currentColor"
            strokeWidth="1.6"
          />
          <circle cx="10" cy="12.4" r="0.95" fill="currentColor" />
          <circle cx="14" cy="12.4" r="0.95" fill="currentColor" />
        </>
      );
    case "devin":
      return (
        <>
          <circle cx="12" cy="12" r="8.2" stroke="currentColor" strokeWidth="1.75" />
          <path
            d="M8.8 15.2 15.2 8.8M9.5 8.8h5.7v5.7"
            stroke="currentColor"
            strokeWidth="1.85"
            strokeLinecap="round"
            strokeLinejoin="round"
          />
          <circle cx="8.8" cy="15.2" r="1.4" fill="currentColor" />
        </>
      );
    case "openrouter":
      return (
        <>
          <circle cx="5.5" cy="12" r="2.1" fill="currentColor" />
          <circle cx="18.2" cy="6.8" r="2.1" fill="currentColor" />
          <circle cx="18.2" cy="17.2" r="2.1" fill="currentColor" />
          <path
            d="M7.6 12h3.4c1.6 0 2.4-5.2 5.1-5.2M11 12c1.6 0 2.4 5.2 5.1 5.2"
            stroke="currentColor"
            strokeWidth="1.85"
            strokeLinecap="round"
          />
        </>
      );
    case "cloudflare":
      return (
        <>
          <path
            d="M6.5 16.8h11.3a3.2 3.2 0 0 0 .6-6.35A5.1 5.1 0 0 0 8.5 8.8a3.8 3.8 0 0 0-2 8Z"
            stroke="currentColor"
            strokeWidth="1.8"
            strokeLinejoin="round"
          />
          <path
            d="M11 13.4h7.2"
            stroke="currentColor"
            strokeWidth="1.6"
            strokeLinecap="round"
          />
        </>
      );
    case "vertex":
      return (
        <>
          <polygon
            points="12,3.4 20,17.8 4,17.8"
            stroke="currentColor"
            strokeWidth="1.75"
            strokeLinejoin="round"
          />
          <path
            d="M12 3.4v8.8m0 0-8 5.6m8-5.6 8 5.6"
            stroke="currentColor"
            strokeWidth="1.5"
            strokeLinejoin="round"
          />
          <circle cx="12" cy="12.2" r="1.65" fill="currentColor" />
        </>
      );
    case "bedrock":
      return (
        <>
          <polygon
            points="12,3.6 19.6,7.6 12,11.6 4.4,7.6"
            stroke="currentColor"
            strokeWidth="1.75"
            strokeLinejoin="round"
          />
          <path
            d="M4.4 12.1 12 16.1l7.6-4M4.4 16.4 12 20.4l7.6-4"
            stroke="currentColor"
            strokeWidth="1.75"
            strokeLinecap="round"
            strokeLinejoin="round"
          />
        </>
      );
  }
}

/** Optional hidden SVG `<symbol>` sprite sheet containing all 16 official provider marks. */
export function ProviderSpriteSheet() {
  return (
    <svg
      aria-hidden="true"
      data-testid="provider-sprite-sheet"
      className="pointer-events-none fixed h-0 w-0 overflow-hidden"
    >
      <defs>
        {SUPPORTED_PROVIDER_BRANDS.map((brand) => (
          <symbol
            key={brand}
            id={PROVIDER_BRAND_META[brand].spriteId}
            viewBox="0 0 24 24"
            fill="none"
          >
            {renderKnownBrandPaths(brand)}
          </symbol>
        ))}
      </defs>
    </svg>
  );
}

/** Renders the monochrome vector SVG mark for any known brand or clean fallback monogram/glyph. */
export function renderProviderSprite(
  brand: ProviderBrand,
  svgClass: string,
  fallbackMonogram?: string | null,
): ReactNode {
  if (brand !== "unknown") {
    return (
      <svg
        viewBox="0 0 24 24"
        fill="none"
        data-sprite-id={PROVIDER_BRAND_META[brand].spriteId}
        className={svgClass}
        aria-hidden="true"
      >
        {renderKnownBrandPaths(brand)}
      </svg>
    );
  }

  if (fallbackMonogram) {
    return (
      <svg
        viewBox="0 0 24 24"
        fill="none"
        data-sprite-id="provider-sprite-monogram"
        className={svgClass}
        aria-hidden="true"
      >
        <rect
          x="3.25"
          y="3.25"
          width="17.5"
          height="17.5"
          rx="5"
          stroke="currentColor"
          strokeWidth="1.65"
        />
        <text
          x="12"
          y="16.2"
          textAnchor="middle"
          fill="currentColor"
          className="text-meta font-semibold"
        >
          {fallbackMonogram}
        </text>
      </svg>
    );
  }

  return (
    <svg
      viewBox="0 0 24 24"
      fill="none"
      data-sprite-id="provider-sprite-unknown"
      className={svgClass}
      aria-hidden="true"
    >
      <rect
        x="5.25"
        y="5.25"
        width="13.5"
        height="13.5"
        rx="3.25"
        transform="rotate(45 12 12)"
        stroke="currentColor"
        strokeWidth="1.75"
      />
      <circle cx="12" cy="12" r="2" fill="currentColor" />
    </svg>
  );
}
