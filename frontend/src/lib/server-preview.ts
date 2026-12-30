/**
 * Pure frontend read-only CPA server URL normalization preview.
 * Mirrors domain.NewCPAServer dual trust-zone rules (https:// remote/loopback,
 * http:// strict loopback only) without mutating user input.
 */

export type ServerPreviewResult =
  | { readonly kind: "empty" }
  | {
      readonly kind: "valid";
      readonly normalizedUrl: string;
      readonly strippedManagementSuffix: boolean;
    }
  | {
      readonly kind: "invalid";
      readonly reason: string;
    };

function parseStrictIPv4(host: string): [number, number, number, number] | null {
  if (
    !/^(?:0|[1-9]\d{0,2})\.(?:0|[1-9]\d{0,2})\.(?:0|[1-9]\d{0,2})\.(?:0|[1-9]\d{0,2})$/.test(
      host,
    )
  ) {
    return null;
  }
  const parts = host.split(".").map((part) => Number(part));
  if (parts.length !== 4 || parts.some((n) => !Number.isInteger(n) || n < 0 || n > 255)) {
    return null;
  }
  return [parts[0]!, parts[1]!, parts[2]!, parts[3]!];
}

function parseStrictIPv6(host: string): Uint8Array | null {
  if (!host || host.includes("%") || host.includes(":::")) {
    return null;
  }
  if (
    (host.startsWith(":") && !host.startsWith("::")) ||
    (host.endsWith(":") && !host.endsWith("::"))
  ) {
    return null;
  }

  const halves = host.split("::");
  if (halves.length > 2) {
    return null;
  }

  const parseGroups = (segment: string, allowTrailingIPv4: boolean): number[] | null => {
    if (!segment) {
      return [];
    }
    const tokens = segment.split(":");
    const groups: number[] = [];
    for (let i = 0; i < tokens.length; i++) {
      const token = tokens[i]!;
      if (allowTrailingIPv4 && i === tokens.length - 1 && token.includes(".")) {
        const v4 = parseStrictIPv4(token);
        if (!v4) {
          return null;
        }
        groups.push((v4[0] << 8) | v4[1], (v4[2] << 8) | v4[3]);
        continue;
      }
      if (!/^[0-9a-fA-F]{1,4}$/.test(token)) {
        return null;
      }
      groups.push(Number.parseInt(token, 16));
    }
    return groups;
  };

  let words: number[];
  if (halves.length === 1) {
    const parsed = parseGroups(halves[0]!, true);
    if (!parsed || parsed.length !== 8) {
      return null;
    }
    words = parsed;
  } else {
    const left = parseGroups(halves[0]!, false);
    const right = parseGroups(halves[1]!, true);
    if (!left || !right || left.length + right.length >= 8) {
      return null;
    }
    const zeroFill = new Array<number>(8 - left.length - right.length).fill(0);
    words = [...left, ...zeroFill, ...right];
  }

  const bytes = new Uint8Array(16);
  for (let i = 0; i < 8; i++) {
    const word = words[i]!;
    bytes[i * 2] = (word >> 8) & 0xff;
    bytes[i * 2 + 1] = word & 0xff;
  }
  return bytes;
}

function isIPv4MappedIPv6(bytes: Uint8Array): boolean {
  for (let i = 0; i < 10; i++) {
    if (bytes[i] !== 0) {
      return false;
    }
  }
  return bytes[10] === 0xff && bytes[11] === 0xff;
}

function isUnspecifiedIP(rawHost: string): boolean {
  let h = rawHost.trim().toLowerCase();
  if (h.startsWith("[") && h.endsWith("]")) {
    h = h.slice(1, -1);
  }
  const v4 = parseStrictIPv4(h);
  if (v4) {
    return v4[0] === 0 && v4[1] === 0 && v4[2] === 0 && v4[3] === 0;
  }
  const v6 = parseStrictIPv6(h);
  if (!v6) {
    return false;
  }
  if (isIPv4MappedIPv6(v6)) {
    return v6[12] === 0 && v6[13] === 0 && v6[14] === 0 && v6[15] === 0;
  }
  return v6.every((b) => b === 0);
}

/**
 * Reports whether rawHost is exact "localhost" (case-insensitive, no subdomain
 * or trailing dot) or a numeric loopback IP literal without an IPv6 zone.
 */
export function isLoopbackHost(rawHost: string): boolean {
  let h = rawHost.trim();
  if (!h) {
    return false;
  }
  if (h.startsWith("[") && h.endsWith("]")) {
    h = h.slice(1, -1);
  }
  if (h.includes("%")) {
    return false;
  }
  const lower = h.toLowerCase();
  if (lower === "localhost") {
    return true;
  }
  const v4 = parseStrictIPv4(lower);
  if (v4) {
    return v4[0] === 127;
  }
  const v6 = parseStrictIPv6(lower);
  if (!v6) {
    return false;
  }
  if (isIPv4MappedIPv6(v6)) {
    return v6[12] === 127;
  }
  for (let i = 0; i < 15; i++) {
    if (v6[i] !== 0) {
      return false;
    }
  }
  return v6[15] === 1;
}

function isForbiddenServerHost(rawHost: string): boolean {
  let h = rawHost.trim().toLowerCase();
  if (h.startsWith("[") && h.endsWith("]")) {
    h = h.slice(1, -1);
  }
  if (!h || h.includes("%") || h.endsWith(".") || h.endsWith(".localhost")) {
    return true;
  }
  return isUnspecifiedIP(h);
}

function isSafeRawPath(rawPath: string): boolean {
  for (const segment of rawPath.split("/")) {
    if (!segment) {
      continue;
    }
    let decoded: string;
    try {
      decoded = decodeURIComponent(segment);
    } catch {
      return false;
    }
    if (
      decoded === "." ||
      decoded === ".." ||
      decoded.includes("/") ||
      decoded.includes("\\")
    ) {
      return false;
    }
  }
  return true;
}

export function previewNormalizedServerUrl(raw: string): ServerPreviewResult {
  const trimmed = raw.trim();
  if (!trimmed) {
    return { kind: "empty" };
  }

  if (/[\u0000-\u001f\u007f\s]/.test(trimmed)) {
    return {
      kind: "invalid",
      reason: "服务地址不得包含空格或不可见控制字符。",
    };
  }

  if (trimmed.includes("\\")) {
    return {
      kind: "invalid",
      reason: "服务地址不得包含反斜杠（\\）。",
    };
  }

  if (trimmed.includes("?") || trimmed.includes("#")) {
    return {
      kind: "invalid",
      reason: "请移除地址末尾的查询参数（?）或锚点（#）。",
    };
  }

  const schemeMatch = /^([a-zA-Z][a-zA-Z0-9+.-]*):\/\/(.*)$/.exec(trimmed);
  if (!schemeMatch) {
    return {
      kind: "invalid",
      reason: "请输入以 https:// 或本机回环 http:// 开头的 CPA 服务地址。",
    };
  }

  const scheme = schemeMatch[1]!.toLowerCase();
  if (scheme !== "https" && scheme !== "http") {
    return {
      kind: "invalid",
      reason: "仅支持 https:// 服务地址，或本机回环（localhost / 127.0.0.1 / [::1]）的 http:// 地址。",
    };
  }

  const remainder = schemeMatch[2]!;
  const slashIdx = remainder.indexOf("/");
  const rawAuthority = slashIdx >= 0 ? remainder.slice(0, slashIdx) : remainder;
  const rawPath = slashIdx >= 0 ? remainder.slice(slashIdx) : "";

  if (!rawAuthority) {
    return {
      kind: "invalid",
      reason: "缺少有效的主机名。",
    };
  }

  if (rawAuthority.includes("@")) {
    return {
      kind: "invalid",
      reason: "请勿在服务地址中内嵌用户名或认证信息。",
    };
  }

  let rawHost: string;
  let rawPort = "";
  if (rawAuthority.startsWith("[")) {
    const closeIdx = rawAuthority.indexOf("]");
    if (closeIdx < 0) {
      return {
        kind: "invalid",
        reason: "IPv6 主机名缺少闭合方括号。",
      };
    }
    const innerIPv6 = rawAuthority.slice(1, closeIdx);
    if (!parseStrictIPv6(innerIPv6)) {
      return {
        kind: "invalid",
        reason: "IPv6 服务地址无效，且不允许附带网卡区域标识。",
      };
    }
    rawHost = `[${innerIPv6.toLowerCase()}]`;
    const afterBracket = rawAuthority.slice(closeIdx + 1);
    if (afterBracket) {
      if (!afterBracket.startsWith(":") || afterBracket.length === 1) {
        return {
          kind: "invalid",
          reason: "服务端口格式无效，请输入 1–65535 之间的端口。",
        };
      }
      rawPort = afterBracket.slice(1);
    }
  } else {
    const firstColon = rawAuthority.indexOf(":");
    const lastColon = rawAuthority.lastIndexOf(":");
    if (firstColon !== lastColon) {
      return {
        kind: "invalid",
        reason: "IPv6 地址请使用方括号包裹（如 [::1]），或检查端口格式。",
      };
    }
    if (firstColon >= 0) {
      rawHost = rawAuthority.slice(0, firstColon);
      rawPort = rawAuthority.slice(firstColon + 1);
      if (!rawPort) {
        return {
          kind: "invalid",
          reason: "请移除主机名末尾多余的冒号或补全有效端口。",
        };
      }
    } else {
      rawHost = rawAuthority;
    }
  }

  if (!rawHost) {
    return {
      kind: "invalid",
      reason: "缺少有效的主机名。",
    };
  }

  let portNum: number | null = null;
  if (rawPort !== "") {
    if (!/^\d+$/.test(rawPort)) {
      return {
        kind: "invalid",
        reason: "服务端口格式无效，请输入 1–65535 之间的端口。",
      };
    }
    const parsedPort = Number(rawPort);
    if (!Number.isInteger(parsedPort) || parsedPort < 1 || parsedPort > 65535) {
      return {
        kind: "invalid",
        reason: "服务端口超出有效范围（1–65535）。",
      };
    }
    portNum = parsedPort;
  }

  let parsed: URL;
  try {
    parsed = new URL(trimmed);
  } catch {
    return {
      kind: "invalid",
      reason: "服务地址格式无效，请检查域名与反向代理路径。",
    };
  }

  // Reject non-canonical WHATWG IPv4 shorthand rewrites (e.g. 127.1, 2130706433, 0x7f000001).
  if (
    !rawHost.startsWith("[") &&
    parseStrictIPv4(parsed.hostname) !== null &&
    parseStrictIPv4(rawHost) === null
  ) {
    return {
      kind: "invalid",
      reason: "服务地址主机名格式无效，请使用标准域名或十进制点分 IP。",
    };
  }

  if (isForbiddenServerHost(rawHost) || isForbiddenServerHost(parsed.hostname)) {
    return {
      kind: "invalid",
      reason: "不支持未指定通配地址（0.0.0.0 / [::]）、*.localhost 子域或末尾带点的主机名。",
    };
  }

  if (scheme === "http" && !isLoopbackHost(rawHost)) {
    return {
      kind: "invalid",
      reason: "明文 http:// 仅允许本机回环地址（localhost、127.0.0.1、[::1]），远端服务请使用 https://。",
    };
  }

  if (!isSafeRawPath(rawPath)) {
    return {
      kind: "invalid",
      reason: "服务地址不支持相对路径段（. 或 ..）或编码路径分隔符。",
    };
  }

  let pathname = parsed.pathname.replace(/\/+$/, "");
  let strippedManagementSuffix = false;

  for (const suffix of ["/v8/management", "/v0/management", "/management.html"]) {
    if (pathname.endsWith(suffix)) {
      pathname = pathname.slice(0, -suffix.length);
      strippedManagementSuffix = true;
      break;
    }
  }
  pathname = pathname.replace(/\/+$/, "");

  const canonicalHost = rawHost.toLowerCase();
  const defaultPort = scheme === "http" ? 80 : 443;
  const hostWithPort =
    portNum !== null && portNum !== defaultPort
      ? `${canonicalHost}:${portNum}`
      : canonicalHost;

  return {
    kind: "valid",
    normalizedUrl: `${scheme}://${hostWithPort}${pathname}`,
    strippedManagementSuffix,
  };
}
