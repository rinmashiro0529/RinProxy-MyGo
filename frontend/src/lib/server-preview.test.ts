import { readFileSync } from "node:fs";
import { resolve } from "node:path";
import { describe, expect, it } from "vitest";
import {
  isLoopbackHost,
  previewNormalizedServerUrl,
} from "@/lib/server-preview";

interface GoldenServerUrlCase {
  readonly id: string;
  readonly input: string;
  readonly expect: {
    readonly outcome: "accept" | "reject";
    readonly canonical?: string;
  };
}

describe("server-preview dual trust-zone & canonicalization", () => {
  it("classifies loopback hosts identically to domain.IsLoopbackHost", () => {
    for (const valid of [
      "localhost",
      "LOCALHOST",
      "127.0.0.1",
      "127.255.255.254",
      "[::1]",
      "::1",
      "[::ffff:127.0.0.1]",
    ]) {
      expect(isLoopbackHost(valid), valid).toBe(true);
    }

    for (const rejected of [
      "",
      "0.0.0.0",
      "[::]",
      "::",
      "sub.localhost",
      "localhost.",
      "127.0.0.1.nip.io",
      "192.168.1.10",
      "10.0.0.1",
      "[::1%eth0]",
      "127.1",
      "2130706433",
    ]) {
      expect(isLoopbackHost(rejected), rejected).toBe(false);
    }
  });

  it("accepts loopback http:// and omits default :80 while stripping management suffixes single-pass", () => {
    expect(
      previewNormalizedServerUrl("http://127.0.0.1:8317/v8/management/"),
    ).toEqual({
      kind: "valid",
      normalizedUrl: "http://127.0.0.1:8317",
      strippedManagementSuffix: true,
    });

    expect(previewNormalizedServerUrl("HTTP://LOCALHOST:80/")).toEqual({
      kind: "valid",
      normalizedUrl: "http://localhost",
      strippedManagementSuffix: false,
    });

    expect(
      previewNormalizedServerUrl("http://[::1]:8317/proxy/v0/management"),
    ).toEqual({
      kind: "valid",
      normalizedUrl: "http://[::1]:8317/proxy",
      strippedManagementSuffix: true,
    });

    expect(
      previewNormalizedServerUrl("http://127.12.34.56:80/management.html"),
    ).toEqual({
      kind: "valid",
      normalizedUrl: "http://127.12.34.56",
      strippedManagementSuffix: true,
    });

    expect(
      previewNormalizedServerUrl(
        "http://localhost:8317/v8/management/v8/management/",
      ),
    ).toEqual({
      kind: "valid",
      normalizedUrl: "http://localhost:8317/v8/management",
      strippedManagementSuffix: true,
    });
  });

  it("accepts https:// remote and loopback endpoints, omitting default :443", () => {
    expect(
      previewNormalizedServerUrl("HTTPS://CPA.EXAMPLE:443/proxy/v8/management/"),
    ).toEqual({
      kind: "valid",
      normalizedUrl: "https://cpa.example/proxy",
      strippedManagementSuffix: true,
    });

    expect(previewNormalizedServerUrl("https://[::1]:443/p%20q")).toEqual({
      kind: "valid",
      normalizedUrl: "https://[::1]/p%20q",
      strippedManagementSuffix: false,
    });
  });

  it("strictly rejects non-loopback http://, unspecified IPs, *.localhost, trailing dots, and shorthand IPv4", () => {
    const rejectedInputs = [
      "http://cpa.example",
      "http://192.168.1.10:8317",
      "http://10.0.0.1:8317",
      "http://127.0.0.1.nip.io:8317",
      "http://0.0.0.0:8317",
      "https://0.0.0.0:8317",
      "http://[::]:8317",
      "https://[::]:8317",
      "http://sub.localhost:8317",
      "https://sub.localhost:8443",
      "http://localhost.:8317",
      "https://cpa.example.:8443",
      "http://127.1:8317",
      "http://2130706433:8317",
      "http://0x7f000001:8317",
      "http://[::1%25eth0]:8317",
      "https://@cpa.example",
      "https://cpa.example/?",
      "https://cpa.example/#",
      "https://cpa.example:",
      "https://cpa.example:0",
      "https://cpa.example:65536",
      "https://[vague]",
    ];

    for (const raw of rejectedInputs) {
      expect(previewNormalizedServerUrl(raw).kind, raw).toBe("invalid");
    }
  });

  it("matches all golden vectors in testdata/connection/server-urls-v1.json", () => {
    const fixturePath = resolve(
      __dirname,
      "../../../testdata/connection/server-urls-v1.json",
    );
    const parsed = JSON.parse(readFileSync(fixturePath, "utf8")) as {
      readonly cases: readonly GoldenServerUrlCase[];
    };
    expect(parsed.cases).toHaveLength(26);

    for (const tc of parsed.cases) {
      const res = previewNormalizedServerUrl(tc.input);
      if (tc.input.trim() === "") {
        expect(res.kind, tc.id).toBe("empty");
        continue;
      }
      if (tc.expect.outcome === "accept") {
        expect(res.kind, tc.id).toBe("valid");
        if (res.kind === "valid") {
          expect(res.normalizedUrl, tc.id).toBe(tc.expect.canonical);
        }
      } else {
        expect(res.kind, tc.id).toBe("invalid");
      }
    }
  });
});
