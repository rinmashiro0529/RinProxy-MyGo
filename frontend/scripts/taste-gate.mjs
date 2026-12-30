#!/usr/bin/env node
import { existsSync, readdirSync, readFileSync } from "node:fs";
import { dirname, extname, join, relative, sep } from "node:path";
import { fileURLToPath, pathToFileURL } from "node:url";
import ts from "typescript";

export const RULE_IDS = Object.freeze([
  "R01",
  "R02",
  "R03",
  "R04",
  "R05",
  "R06",
  "R07",
  "R08",
  "R09",
  "R10",
  "R11",
  "R12",
  "R13",
  "R14",
  "R15",
]);

function loadForbiddenUserDictionary() {
  const dictPath = join(
    dirname(fileURLToPath(import.meta.url)),
    "..",
    "src",
    "lib",
    "forbidden-terms.json",
  );
  if (!existsSync(dictPath)) {
    return { terms: [], patterns: [] };
  }
  const raw = JSON.parse(readFileSync(dictPath, "utf8"));
  const terms = Array.isArray(raw.terms)
    ? raw.terms.map((term) => ({ term, lower: String(term).toLowerCase() }))
    : [];
  const patterns = Array.isArray(raw.patterns)
    ? raw.patterns.map((pattern) => ({
        raw: String(pattern),
        regex: new RegExp(String(pattern), "i"),
      }))
    : [];
  return { terms, patterns };
}

const FORBIDDEN_DICTIONARY = loadForbiddenUserDictionary();

const USER_FACING_JSX_ATTRS = new Set([
  "label",
  "ariaLabel",
  "aria-label",
  "title",
  "placeholder",
  "description",
  "subtitle",
  "emptyText",
  "helperText",
  "tooltip",
  "confirmLabel",
  "cancelLabel",
  "heading",
  "summary",
]);

const NON_COPY_OBJECT_KEYS = new Set([
  "id",
  "key",
  "value",
  "kind",
  "type",
  "code",
  "mode",
  "state",
  "status",
  "phase",
  "protocol",
  "provider",
  "reader",
  "scope",
  "role",
  "variant",
  "tone",
  "size",
  "icon",
  "shortcut",
  "testId",
  "dataTestId",
  "className",
  "href",
  "url",
  "path",
]);

const USER_COPY_DECL_NAME_RE =
  /(?:_COPY|_LABELS|REASON_MESSAGES|ERROR_MESSAGES|CABIN_LABELS|SECTION_LABELS|LENS_OPTIONS|EFFORT_OPTIONS|NEXUS_CABINS)$/;
const USER_COPY_FN_NAME_RE =
  /^(?:describe[A-Z]\w*(?:Error|Failure|Code|Status|Notice)|format[A-Z]\w*(?:Label|Status|Completeness|Summary|Notice|Health|Tier|Channel|Mode|Permission))$/;
const CODE_SNIPPET_EXEMPT_RE =
  /(?:ANTHROPIC_BASE_URL|OPENAI_BASE_URL|ANTHROPIC_AUTH_TOKEN|OPENAI_API_KEY|"mcpServers"|curl\s+-|export\s+[A-Z0-9_]+=|\$env:[A-Z0-9_]+\s*=)/;

function findForbiddenTermsInUserText(text) {
  if (!text || !text.trim()) return [];
  if (CODE_SNIPPET_EXEMPT_RE.test(text)) return [];
  const lower = text.toLowerCase();
  const hits = [];
  for (const { term, lower: termLower } of FORBIDDEN_DICTIONARY.terms) {
    if (lower.includes(termLower)) {
      hits.push(term);
    }
  }
  for (const { regex } of FORBIDDEN_DICTIONARY.patterns) {
    const match = regex.exec(text);
    if (match) {
      hits.push(match[0]);
    }
  }
  return hits;
}

function extractUserStringsFromOutputExpr(expr, out) {
  if (!expr) return;
  if (ts.isStringLiteralLike(expr)) {
    out.push({ text: expr.text, node: expr });
    return;
  }
  if (ts.isTemplateExpression(expr)) {
    if (expr.head.text) out.push({ text: expr.head.text, node: expr.head });
    for (const span of expr.templateSpans) {
      extractUserStringsFromOutputExpr(span.expression, out);
      if (span.literal.text) {
        out.push({ text: span.literal.text, node: span.literal });
      }
    }
    return;
  }
  if (
    ts.isParenthesizedExpression(expr) ||
    ts.isAsExpression(expr) ||
    ts.isSatisfiesExpression(expr) ||
    ts.isNonNullExpression(expr)
  ) {
    extractUserStringsFromOutputExpr(expr.expression, out);
    return;
  }
  if (ts.isConditionalExpression(expr)) {
    extractUserStringsFromOutputExpr(expr.whenTrue, out);
    extractUserStringsFromOutputExpr(expr.whenFalse, out);
    return;
  }
  if (ts.isBinaryExpression(expr)) {
    const op = expr.operatorToken.kind;
    if (
      op === ts.SyntaxKind.QuestionQuestionToken ||
      op === ts.SyntaxKind.BarBarToken ||
      op === ts.SyntaxKind.PlusToken
    ) {
      extractUserStringsFromOutputExpr(expr.left, out);
      extractUserStringsFromOutputExpr(expr.right, out);
    } else if (op === ts.SyntaxKind.AmpersandAmpersandToken) {
      extractUserStringsFromOutputExpr(expr.right, out);
    }
    return;
  }
  if (ts.isArrayLiteralExpression(expr)) {
    for (const el of expr.elements) {
      extractUserStringsFromOutputExpr(el, out);
    }
    return;
  }
  if (ts.isObjectLiteralExpression(expr)) {
    for (const prop of expr.properties) {
      if (ts.isPropertyAssignment(prop)) {
        const propKey = getPropertyNameText(prop.name);
        if (propKey && NON_COPY_OBJECT_KEYS.has(propKey)) {
          continue;
        }
        extractUserStringsFromOutputExpr(prop.initializer, out);
      }
    }
    return;
  }
  if (
    ts.isCallExpression(expr) &&
    ts.isPropertyAccessExpression(expr.expression) &&
    expr.expression.name.text === "join"
  ) {
    extractUserStringsFromOutputExpr(expr.expression.expression, out);
    if (expr.arguments[0]) {
      extractUserStringsFromOutputExpr(expr.arguments[0], out);
    }
  }
}

const EXCLUDED_TOP_DIRS = new Set(["test", "bindings", "dev"]);
const CLASS_HELPER_NAMES = new Set(["cn", "clsx", "twMerge", "twJoin", "cva"]);
const DRAG_ALLOWED_FILE_RE =
  /(?:^|\/)(?:motion-tokens|.*(?:drag|resize|resizable|sortable|swimlane|toast))(?:[-.\/]|$)/i;
const ACCENT_ALLOWED_FILE_RE =
  /(?:^|\/)(?:brand-mark|button|top-bar)\.(?:ts|tsx)$/;
const POINTER_ALLOWED_FILE_RE = /(?:^|\/)external-link\.tsx$/;

const ARBITRARY_FONT_SIZE_RE = /(?:^|[\s:!])text-\[(?:\d|\.\d|length:)/;
const BARE_TEXT_SCALE_RE =
  /(?:^|[\s:!])-?text-(?:xs|sm|base|lg|xl|[2-9]xl)(?=$|[\s/])/;
const ARBITRARY_RADIUS_RE =
  /(?:^|[\s:!])rounded(?:-[trblse]{1,2})?-\[(?:\d|\.\d)/;
const ARBITRARY_SHADOW_RE = /(?:^|[\s:!])shadow-\[/;
const HARDCODED_DURATION_RE = /(?:^|[\s:!])duration-\d+\b/;
const MANUAL_FOCUS_RING_RE = /(?:^|[\s:!])focus:ring(?:-\d+)?\b/;
const RAW_COLOR_CLASS_RE =
  /(?:^|[\s:!])(?:bg|text|border|ring|fill|stroke|from|via|to)-\[(?:#[0-9a-fA-F]{3,8}|rgba?\(|hsla?\(|oklch\()/;
const RAW_COLOR_VALUE_RE =
  /^(?:#[0-9a-fA-F]{3,8}|rgba?\s*\(|hsla?\s*\(|hwb\s*\()/i;
const POINTER_CURSOR_RE = /(?:^|[\s:!])cursor-pointer\b/;
const TERRACOTTA_BG_RE = /(?:^|[\s:!])bg-accent(?:-[\w-]+)?(?:\/\d+)?\b/;
const CLOSED_BORDER_TOKEN_RE =
  /^(?:border|border-(?:line|line-strong|subtle|strong|default|border|neutral-line|ok-line|warn-line|danger-line|accent)(?:\/\d+)?)$/;
const STATUS_DOT_BG_RE =
  /\bbg-(?:ok|warn|danger|healthy|streaming|cooldown|fatal|emerald|amber|red|rose|blue|indigo|violet)(?:-[\w-]+)?\b/;
const SECRET_IDENT_RE =
  /(?:secret|handleId|confirmHandle|secretHandle|managementKey|apiKey|password|rawToken|bearerToken|privateKey)/i;
const NO_OVERLAP_IDENT_RE =
  /(?:noOverlap|retentionUnknown|hasNoOverlap|isNoOverlap|windowNoOverlap)/i;
const COST_FIELD_RE =
  /^(?:cost|costUsd|costMicros|costTotalMicros|totalCost|amount|amountUsd|spend|spendUsd|usd)$/i;
const COST_GUARD_RE =
  /(?:noOverlap|retentionUnknown|coverage|currency|billingTier|canSum|canAggregate|comparable|overlap)/i;
const INLINE_COLOR_PROPS = new Set([
  "color",
  "backgroundColor",
  "borderColor",
  "background",
  "outlineColor",
  "fill",
  "stroke",
]);
const BORDERED_SURFACE_INTRINSICS = new Set([
  "div",
  "section",
  "article",
  "aside",
]);
const BROWSER_STORAGE_GLOBALS = new Set([
  "localStorage",
  "sessionStorage",
  "indexedDB",
]);
const WINDOW_LIKE_RECEIVERS = new Set(["window", "globalThis", "self"]);

function normalizePath(filePath) {
  return filePath.split(sep).join("/");
}

function posOf(sourceFile, nodeOrPos) {
  const pos =
    typeof nodeOrPos === "number"
      ? nodeOrPos
      : nodeOrPos.getStart(sourceFile, false);
  const lc = sourceFile.getLineAndCharacterOfPosition(Math.max(0, pos));
  return { line: lc.line + 1, column: lc.character + 1 };
}

function getPropertyNameText(nameNode) {
  if (!nameNode) return null;
  if (
    ts.isIdentifier(nameNode) ||
    ts.isStringLiteral(nameNode) ||
    ts.isNumericLiteral(nameNode)
  ) {
    return nameNode.text;
  }
  if (
    ts.isComputedPropertyName(nameNode) &&
    ts.isStringLiteralLike(nameNode.expression)
  ) {
    return nameNode.expression.text;
  }
  return null;
}

function getJsxTagName(tagNameNode) {
  if (ts.isIdentifier(tagNameNode)) return tagNameNode.text;
  if (ts.isPropertyAccessExpression(tagNameNode)) {
    return `${tagNameNode.expression.getText()}.${tagNameNode.name.text}`;
  }
  return tagNameNode.getText();
}

function getJsxAttributes(openingLike) {
  return openingLike.attributes?.properties ?? [];
}

function findJsxAttr(openingLike, attrName) {
  for (const prop of getJsxAttributes(openingLike)) {
    if (ts.isJsxAttribute(prop) && prop.name.getText() === attrName) {
      return prop;
    }
  }
  return null;
}

function getStaticAttrString(attr) {
  if (!attr || !attr.initializer) return attr ? "" : null;
  if (ts.isStringLiteral(attr.initializer)) return attr.initializer.text;
  if (
    ts.isJsxExpression(attr.initializer) &&
    attr.initializer.expression &&
    ts.isStringLiteralLike(attr.initializer.expression)
  ) {
    return attr.initializer.expression.text;
  }
  return null;
}

function extractClassStringsFromExpr(expr, out) {
  if (!expr) return;
  if (ts.isStringLiteralLike(expr)) {
    out.push({ text: expr.text, node: expr });
    return;
  }
  if (ts.isTemplateExpression(expr)) {
    if (expr.head.text) out.push({ text: expr.head.text, node: expr.head });
    for (const span of expr.templateSpans) {
      extractClassStringsFromExpr(span.expression, out);
      if (span.literal.text) {
        out.push({ text: span.literal.text, node: span.literal });
      }
    }
    return;
  }
  if (ts.isParenthesizedExpression(expr)) {
    extractClassStringsFromExpr(expr.expression, out);
    return;
  }
  if (ts.isConditionalExpression(expr)) {
    extractClassStringsFromExpr(expr.whenTrue, out);
    extractClassStringsFromExpr(expr.whenFalse, out);
    return;
  }
  if (ts.isBinaryExpression(expr)) {
    extractClassStringsFromExpr(expr.left, out);
    extractClassStringsFromExpr(expr.right, out);
    return;
  }
  if (ts.isArrayLiteralExpression(expr)) {
    for (const el of expr.elements) extractClassStringsFromExpr(el, out);
    return;
  }
  if (ts.isObjectLiteralExpression(expr)) {
    for (const prop of expr.properties) {
      if (ts.isPropertyAssignment(prop)) {
        const keyText = getPropertyNameText(prop.name);
        if (keyText && /\s|-/.test(keyText)) {
          out.push({ text: keyText, node: prop.name });
        }
        extractClassStringsFromExpr(prop.initializer, out);
      }
    }
    return;
  }
  if (ts.isCallExpression(expr)) {
    for (const arg of expr.arguments) extractClassStringsFromExpr(arg, out);
  }
}

function hasClosedBorderToken(classText) {
  const tokens = classText.split(/\s+/).filter(Boolean);
  if (
    tokens.some(
      (t) =>
        t === "border-0" ||
        t === "border-none" ||
        t === "border-transparent",
    )
  ) {
    return false;
  }
  return tokens.some((raw) => {
    const core = raw.includes(":") ? raw.slice(raw.lastIndexOf(":") + 1) : raw;
    return /^border(?:-[248])?$/.test(core);
  });
}

function isBorderedSurfaceElement(jsxNode) {
  const opening = ts.isJsxElement(jsxNode)
    ? jsxNode.openingElement
    : jsxNode;
  const tag = getJsxTagName(opening.tagName);
  if (tag === "Card") {
    const classAttr = findJsxAttr(opening, "className");
    const strs = [];
    if (classAttr?.initializer) {
      if (ts.isStringLiteral(classAttr.initializer)) {
        strs.push({ text: classAttr.initializer.text });
      } else if (ts.isJsxExpression(classAttr.initializer)) {
        extractClassStringsFromExpr(classAttr.initializer.expression, strs);
      }
    }
    const merged = strs.map((s) => s.text).join(" ");
    if (/\bborder-(?:0|none)\b/.test(merged)) return false;
    return true;
  }
  if (!BORDERED_SURFACE_INTRINSICS.has(tag)) return false;
  const classAttr = findJsxAttr(opening, "className");
  if (!classAttr?.initializer) return false;
  const strs = [];
  if (ts.isStringLiteral(classAttr.initializer)) {
    strs.push({ text: classAttr.initializer.text });
  } else if (ts.isJsxExpression(classAttr.initializer)) {
    extractClassStringsFromExpr(classAttr.initializer.expression, strs);
  }
  return strs.some((s) => hasClosedBorderToken(s.text));
}

function isMotionJsxTag(openingLike) {
  const tag = getJsxTagName(openingLike.tagName);
  return tag.startsWith("motion.") || tag === "MotionDiv";
}

function hasAncestorJsxTag(node, tagNames) {
  let cur = node.parent;
  while (cur) {
    if (ts.isJsxElement(cur)) {
      const tag = getJsxTagName(cur.openingElement.tagName);
      if (tagNames.has(tag)) return true;
    }
    if (
      ts.isFunctionDeclaration(cur) ||
      ts.isFunctionExpression(cur) ||
      ts.isArrowFunction(cur)
    ) {
      break;
    }
    cur = cur.parent;
  }
  return false;
}

function jsxHasReadableTextOrChildren(jsxElement) {
  for (const child of jsxElement.children) {
    if (ts.isJsxText(child) && child.getText().trim().length > 0) return true;
    if (ts.isJsxExpression(child) && child.expression) return true;
    if (ts.isJsxElement(child) || ts.isJsxSelfClosingElement(child)) {
      const opening = ts.isJsxElement(child) ? child.openingElement : child;
      const tag = getJsxTagName(opening.tagName);
      if (!/Icon$|Svg$|^svg$/.test(tag)) return true;
    }
  }
  return false;
}

function jsxHasIconOrShapeChild(jsxElement) {
  for (const child of jsxElement.children) {
    if (ts.isJsxElement(child) || ts.isJsxSelfClosingElement(child)) {
      const opening = ts.isJsxElement(child) ? child.openingElement : child;
      const tag = getJsxTagName(opening.tagName);
      if (
        tag === "svg" ||
        /^[A-Z]/.test(tag) ||
        findJsxAttr(opening, "data-status-icon")
      ) {
        return true;
      }
    }
    if (ts.isJsxExpression(child) && child.expression) {
      const text = child.expression.getText();
      if (/icon|Icon|glyph|shape|indicator/i.test(text)) return true;
    }
  }
  return false;
}

function isZeroCostLiteral(node) {
  if (!node) return false;
  if (ts.isNumericLiteral(node) && Number(node.text) === 0) return true;
  if (
    ts.isPrefixUnaryExpression(node) &&
    ts.isNumericLiteral(node.operand) &&
    Number(node.operand.text) === 0
  ) {
    return true;
  }
  if (ts.isStringLiteralLike(node)) {
    return /^\s*[$¥€]?\s*0(?:\.0+)?\s*$/.test(node.text);
  }
  return false;
}

export function auditSourceCode(sourceText, filePath = "src/component.tsx") {
  const displayPath = normalizePath(filePath);
  const ext = extname(displayPath).toLowerCase();
  const isTsx = ext === ".tsx";
  const sourceFile = ts.createSourceFile(
    displayPath,
    sourceText,
    ts.ScriptTarget.Latest,
    true,
    isTsx ? ts.ScriptKind.TSX : ts.ScriptKind.TS,
  );

  const violations = [];
  const addViolation = (ruleId, nodeOrPos, message) => {
    const { line, column } = posOf(sourceFile, nodeOrPos);
    violations.push({
      ruleId,
      file: displayPath,
      line,
      column,
      message,
    });
  };

  const diagnostics = sourceFile.parseDiagnostics ?? [];
  if (diagnostics.length > 0) {
    for (const diag of diagnostics) {
      const msg = ts.flattenDiagnosticMessageText(diag.messageText, " ");
      addViolation("SYNTAX_ERROR", diag.start ?? 0, `TS/TSX parse error: ${msg}`);
    }
    return violations;
  }

  const classSpans = [];
  const seenClassNodes = new Set();
  const pushClassSpan = (entry) => {
    if (!seenClassNodes.has(entry.node)) {
      seenClassNodes.add(entry.node);
      classSpans.push(entry);
    }
  };

  const userCopySpans = [];
  const seenCopyNodes = new Set();
  const pushUserCopySpan = (entry) => {
    if (!seenCopyNodes.has(entry.node)) {
      seenCopyNodes.add(entry.node);
      userCopySpans.push(entry);
    }
  };
  const collectUserCopyFromExpr = (expr) => {
    const extracted = [];
    extractUserStringsFromOutputExpr(expr, extracted);
    for (const entry of extracted) pushUserCopySpan(entry);
  };

  const inspectStyleObject = (objExpr) => {
    if (!ts.isObjectLiteralExpression(objExpr)) return;
    for (const prop of objExpr.properties) {
      if (
        !ts.isPropertyAssignment(prop) &&
        !ts.isShorthandPropertyAssignment(prop)
      ) {
        continue;
      }
      const propName = getPropertyNameText(prop.name);
      if (!propName) continue;

      if (propName === "fontSize") {
        addViolation(
          "R01",
          prop,
          "Inline style.fontSize is forbidden; use semantic typography tokens or data-reading-size.",
        );
      }
      if (
        propName === "borderRadius" ||
        propName === "boxShadow" ||
        propName.startsWith("borderTopLeftRadius") ||
        propName.startsWith("borderTopRightRadius") ||
        propName.startsWith("borderBottomLeftRadius") ||
        propName.startsWith("borderBottomRightRadius")
      ) {
        addViolation(
          "R03",
          prop,
          `Inline style.${propName} is forbidden; use radius/elevation tokens.`,
        );
      }
      if (
        propName === "transitionDuration" ||
        propName === "animationDuration"
      ) {
        addViolation(
          "R04",
          prop,
          `Inline style.${propName} is forbidden; use motion tokens (--dur-* / DURATION_MS).`,
        );
      }
      if (
        isTsx &&
        INLINE_COLOR_PROPS.has(propName) &&
        ts.isPropertyAssignment(prop)
      ) {
        const val = prop.initializer;
        if (
          ts.isStringLiteralLike(val) &&
          RAW_COLOR_VALUE_RE.test(val.text.trim())
        ) {
          addViolation(
            "R07",
            val,
            `Raw color literal "${val.text}" in inline style.${propName} is forbidden.`,
          );
        }
      }
    }
  };

  const inspectStyleExpr = (expr) => {
    if (!expr) return;
    if (ts.isObjectLiteralExpression(expr)) {
      inspectStyleObject(expr);
    } else if (ts.isConditionalExpression(expr)) {
      inspectStyleExpr(expr.whenTrue);
      inspectStyleExpr(expr.whenFalse);
    } else if (ts.isParenthesizedExpression(expr)) {
      inspectStyleExpr(expr.expression);
    }
  };

  const checkJsxOpeningRules = (openingLike, enclosingJsxElement) => {
    const tag = getJsxTagName(openingLike.tagName);

    // R06: no-native-select
    if (tag === "select") {
      addViolation(
        "R06",
        openingLike,
        "Native <select> is forbidden; use the custom Radix Select primitive.",
      );
    }

    // R14: <input type="file">
    if (tag === "input") {
      const typeAttr = findJsxAttr(openingLike, "type");
      const typeVal = getStaticAttrString(typeAttr);
      if (typeVal && typeVal.toLowerCase() === "file") {
        addViolation(
          "R14",
          typeAttr ?? openingLike,
          '<input type="file"> is forbidden by ADR-011; use Go host file dialogs + opaque handle IDs.',
        );
      }
    }

    // Collect className strings + style objects
    const classAttr = findJsxAttr(openingLike, "className");
    const elementClassSpans = [];
    if (classAttr?.initializer) {
      if (ts.isStringLiteral(classAttr.initializer)) {
        const entry = {
          text: classAttr.initializer.text,
          node: classAttr.initializer,
        };
        pushClassSpan(entry);
        elementClassSpans.push(entry);
      } else if (
        ts.isJsxExpression(classAttr.initializer) &&
        classAttr.initializer.expression
      ) {
        extractClassStringsFromExpr(
          classAttr.initializer.expression,
          elementClassSpans,
        );
        for (const s of elementClassSpans) pushClassSpan(s);
      }
    }

    const styleAttr = findJsxAttr(openingLike, "style");
    if (
      styleAttr?.initializer &&
      ts.isJsxExpression(styleAttr.initializer) &&
      styleAttr.initializer.expression
    ) {
      inspectStyleExpr(styleAttr.initializer.expression);
    }

    // R15: user-facing JSX string/expression attributes
    for (const prop of getJsxAttributes(openingLike)) {
      if (!ts.isJsxAttribute(prop) || !prop.initializer) continue;
      const attrName = prop.name.getText(sourceFile);
      if (!USER_FACING_JSX_ATTRS.has(attrName)) continue;
      if (ts.isStringLiteral(prop.initializer)) {
        pushUserCopySpan({
          text: prop.initializer.text,
          node: prop.initializer,
        });
      } else if (
        ts.isJsxExpression(prop.initializer) &&
        prop.initializer.expression
      ) {
        collectUserCopyFromExpr(prop.initializer.expression);
      }
    }

    // R10: variant="accent" / tone="accent" outside whitelisted files
    if (!ACCENT_ALLOWED_FILE_RE.test(displayPath)) {
      for (const propName of ["variant", "tone"]) {
        const attr = findJsxAttr(openingLike, propName);
        const val = getStaticAttrString(attr);
        if (val === "accent") {
          addViolation(
            "R10",
            attr,
            `Terracotta ${propName}="accent" exceeds quota; allowed only in brand-mark, primary Button, and top-bar.`,
          );
        }
      }
    }

    // R11: accessible-status-encoding
    const isExplicitStatusBadge =
      tag === "StatusBadge" ||
      tag === "StatusIndicator" ||
      findJsxAttr(openingLike, "data-status-badge") !== null;
    if (isExplicitStatusBadge) {
      const ariaLabel = getStaticAttrString(
        findJsxAttr(openingLike, "aria-label"),
      );
      const labelProp = findJsxAttr(openingLike, "label");
      const iconProp = findJsxAttr(openingLike, "icon");
      const hasText =
        Boolean(ariaLabel && ariaLabel.trim()) ||
        Boolean(labelProp) ||
        (enclosingJsxElement
          ? jsxHasReadableTextOrChildren(enclosingJsxElement)
          : false);
      const hasIcon =
        Boolean(iconProp) ||
        (enclosingJsxElement
          ? jsxHasIconOrShapeChild(enclosingJsxElement)
          : false);
      if (!hasText || !hasIcon) {
        addViolation(
          "R11",
          openingLike,
          "Status badge must encode state with BOTH readable text/aria-label AND an icon/geometric shape.",
        );
      }
    } else if (tag === "span" || tag === "div" || tag === "i") {
      const mergedClass = elementClassSpans.map((s) => s.text).join(" ");
      if (
        /\brounded-full\b/.test(mergedClass) &&
        STATUS_DOT_BG_RE.test(mergedClass)
      ) {
        const ariaHidden = getStaticAttrString(
          findJsxAttr(openingLike, "aria-hidden"),
        );
        const ariaLabel = getStaticAttrString(
          findJsxAttr(openingLike, "aria-label"),
        );
        const hasAriaLabelledBy =
          findJsxAttr(openingLike, "aria-labelledby") !== null;
        const isEmptySelfClosing =
          !enclosingJsxElement || enclosingJsxElement.children.length === 0;
        if (
          isEmptySelfClosing &&
          ariaHidden !== "true" &&
          !(ariaLabel && ariaLabel.trim()) &&
          !hasAriaLabelledBy
        ) {
          addViolation(
            "R11",
            openingLike,
            'Bare color-only status dot is forbidden; pair with visible text + aria-hidden="true" or provide icon + accessible label.',
          );
        }
      }
    }
  };

  const walk = (node, borderDepth) => {
    let nextBorderDepth = borderDepth;

    if (ts.isJsxElement(node)) {
      checkJsxOpeningRules(node.openingElement, node);
      if (isBorderedSurfaceElement(node)) {
        nextBorderDepth = borderDepth + 1;
        if (nextBorderDepth > 2) {
          addViolation(
            "R09",
            node.openingElement,
            `Closed bordered surface nesting depth ${nextBorderDepth} exceeds maximum of 2.`,
          );
        }
      }
    } else if (ts.isJsxSelfClosingElement(node)) {
      checkJsxOpeningRules(node, null);
      if (isBorderedSurfaceElement(node)) {
        nextBorderDepth = borderDepth + 1;
        if (nextBorderDepth > 2) {
          addViolation(
            "R09",
            node,
            `Closed bordered surface nesting depth ${nextBorderDepth} exceeds maximum of 2.`,
          );
        }
      }
    }

    // Reset component-local border nesting depth at nested component definitions
    if (
      (ts.isFunctionDeclaration(node) ||
        ts.isFunctionExpression(node) ||
        ts.isArrowFunction(node)) &&
      node.parent &&
      !ts.isJsxExpression(node.parent) &&
      !ts.isCallExpression(node.parent)
    ) {
      nextBorderDepth = 0;
    }

    // Collect class strings from cn / clsx / twMerge / cva calls
    if (ts.isCallExpression(node)) {
      const calleeName = ts.isIdentifier(node.expression)
        ? node.expression.text
        : ts.isPropertyAccessExpression(node.expression)
          ? node.expression.name.text
          : "";
      if (CLASS_HELPER_NAMES.has(calleeName)) {
        const extracted = [];
        for (const arg of node.arguments) {
          extractClassStringsFromExpr(arg, extracted);
        }
        for (const entry of extracted) pushClassSpan(entry);
      }

      // R14: .arrayBuffer(), .onFileDrop(), addEventListener("mygo:file-drop"), console.*(secret)
      if (ts.isPropertyAccessExpression(node.expression)) {
        const methodName = node.expression.name.text;
        const recvText = node.expression.expression.getText(sourceFile);
        if (methodName === "arrayBuffer") {
          // Allow fetch Response.arrayBuffer only if ever needed? No, plan explicitly locks `.arrayBuffer(` ban in renderer!
          addViolation(
            "R14",
            node,
            "Renderer .arrayBuffer() is forbidden by ADR-011; binary payloads must stay in Go host.",
          );
        }
        if (methodName === "onFileDrop") {
          addViolation(
            "R14",
            node,
            "Renderer .onFileDrop() is forbidden by ADR-011; file drops are handled exclusively by Go host.",
          );
        }
        if (
          recvText === "console" &&
          /^(?:log|info|warn|error|debug|trace|dir)$/.test(methodName)
        ) {
          for (const arg of node.arguments) {
            if (SECRET_IDENT_RE.test(arg.getText(sourceFile))) {
              addViolation(
                "R14",
                arg,
                "Logging secret or handle identifiers via console.* is forbidden.",
              );
            }
          }
        }
      }

      // R12: unguarded .reduce() summing cost/spend fields
      if (
        ts.isPropertyAccessExpression(node.expression) &&
        node.expression.name.text === "reduce" &&
        node.arguments.length >= 1
      ) {
        const reducerFn = node.arguments[0];
        if (
          ts.isArrowFunction(reducerFn) ||
          ts.isFunctionExpression(reducerFn)
        ) {
          const bodyText = reducerFn.body.getText(sourceFile);
          let touchesCostField = false;
          const scanBody = (n) => {
            if (
              ts.isPropertyAccessExpression(n) &&
              COST_FIELD_RE.test(n.name.text)
            ) {
              touchesCostField = true;
            }
            ts.forEachChild(n, scanBody);
          };
          scanBody(reducerFn.body);
          const fullChainText = node.getText(sourceFile);
          if (
            touchesCostField &&
            !COST_GUARD_RE.test(bodyText) &&
            !COST_GUARD_RE.test(fullChainText)
          ) {
            addViolation(
              "R12",
              node,
              "Unguarded .reduce() summing cost/spend fields without coverage/currency/noOverlap guard is forbidden.",
            );
          }
        }
      }
    }

    // R04: non-drag spring physics & bare conditional <motion.*> mount
    if (ts.isPropertyAssignment(node)) {
      const key = getPropertyNameText(node.name);
      if (
        key === "type" &&
        ts.isStringLiteralLike(node.initializer) &&
        node.initializer.text === "spring" &&
        !DRAG_ALLOWED_FILE_RE.test(displayPath)
      ) {
        addViolation(
          "R04",
          node,
          'type: "spring" is forbidden outside drag/resize gesture physics (use EASE_SNAPPY).',
        );
      }
    }
    if (ts.isIdentifier(node)) {
      if (node.text === "SPRING_PILL" || node.text === "SPRING_PANEL") {
        addViolation(
          "R04",
          node,
          `${node.text} underdamped spring is abolished; use EASE_SNAPPY.`,
        );
      }
      if (
        node.text === "SPRING_DRAG" &&
        !DRAG_ALLOWED_FILE_RE.test(displayPath)
      ) {
        // Check if used inside a drag prop on JSX
        let inDragAttr = false;
        let cur = node.parent;
        while (cur && !ts.isJsxOpeningLikeElement(cur)) {
          if (
            ts.isJsxAttribute(cur) &&
            /^drag/i.test(cur.name.getText(sourceFile))
          ) {
            inDragAttr = true;
            break;
          }
          cur = cur.parent;
        }
        if (!inDragAttr) {
          addViolation(
            "R04",
            node,
            "SPRING_DRAG is restricted strictly to interactive drag/resize gestures.",
          );
        }
      }

      // R13: bare identifier localStorage / sessionStorage / indexedDB
      if (BROWSER_STORAGE_GLOBALS.has(node.text)) {
        const parent = node.parent;
        const isPropName =
          (ts.isPropertyAccessExpression(parent) && parent.name === node) ||
          (ts.isPropertyAssignment(parent) && parent.name === node) ||
          (ts.isPropertySignature(parent) && parent.name === node);
        if (!isPropName) {
          addViolation(
            "R13",
            node,
            `Browser storage API "${node.text}" is forbidden; persist state via Go host SQLite/preferences.`,
          );
        }
      }

      // R14: FileReader identifier
      if (node.text === "FileReader") {
        const parent = node.parent;
        const isPropName =
          ts.isPropertyAssignment(parent) && parent.name === node;
        if (!isPropName) {
          addViolation(
            "R14",
            node,
            "FileReader is forbidden in renderer by ADR-011.",
          );
        }
      }
    }

    // R04: bare conditional `{open && <motion.div>}` or `{open ? <motion.div> : null}` without AnimatePresence
    if (ts.isJsxExpression(node) && node.expression) {
      const expr = node.expression;
      const checkConditionalMotion = (branch) => {
        if (!branch) return;
        const unwrapped = ts.isParenthesizedExpression(branch)
          ? branch.expression
          : branch;
        if (
          ts.isJsxElement(unwrapped) ||
          ts.isJsxSelfClosingElement(unwrapped)
        ) {
          const opening = ts.isJsxElement(unwrapped)
            ? unwrapped.openingElement
            : unwrapped;
          if (
            isMotionJsxTag(opening) &&
            findJsxAttr(opening, "layoutId") === null &&
            !hasAncestorJsxTag(
              node,
              new Set(["AnimatePresence", "CollapseGrid"]),
            )
          ) {
            addViolation(
              "R04",
              opening,
              "Conditional <motion.*> mount without AnimatePresence or CollapseGrid causes abrupt unmount snap.",
            );
          }
        }
      };
      if (
        ts.isBinaryExpression(expr) &&
        expr.operatorToken.kind === ts.SyntaxKind.AmpersandAmpersandToken
      ) {
        checkConditionalMotion(expr.right);
      } else if (ts.isConditionalExpression(expr)) {
        const falseIsNullish =
          expr.whenFalse.kind === ts.SyntaxKind.NullKeyword ||
          (ts.isIdentifier(expr.whenFalse) &&
            expr.whenFalse.text === "undefined") ||
          expr.whenFalse.kind === ts.SyntaxKind.FalseKeyword;
        const trueIsNullish =
          expr.whenTrue.kind === ts.SyntaxKind.NullKeyword ||
          (ts.isIdentifier(expr.whenTrue) &&
            expr.whenTrue.text === "undefined") ||
          expr.whenTrue.kind === ts.SyntaxKind.FalseKeyword;
        if (falseIsNullish) checkConditionalMotion(expr.whenTrue);
        if (trueIsNullish) checkConditionalMotion(expr.whenFalse);
      }
    }

    // R12: ternary / nullish coalescing fallback to 0 on noOverlap / retentionUnknown
    if (ts.isConditionalExpression(node)) {
      const condText = node.condition.getText(sourceFile);
      if (NO_OVERLAP_IDENT_RE.test(condText)) {
        if (
          isZeroCostLiteral(node.whenTrue) ||
          isZeroCostLiteral(node.whenFalse)
        ) {
          addViolation(
            "R12",
            node,
            "Falling back noOverlap / retentionUnknown to 0 falsifies financial metrics; render explicit N/A or non-overlapping state.",
          );
        }
      }
    }
    if (
      ts.isBinaryExpression(node) &&
      (node.operatorToken.kind === ts.SyntaxKind.QuestionQuestionToken ||
        node.operatorToken.kind === ts.SyntaxKind.BarBarToken)
    ) {
      if (
        NO_OVERLAP_IDENT_RE.test(node.left.getText(sourceFile)) &&
        isZeroCostLiteral(node.right)
      ) {
        addViolation(
          "R12",
          node,
          "Coalescing noOverlap / retentionUnknown to 0 is forbidden.",
        );
      }
    }

    // R13 & R14: PropertyAccessExpression & ElementAccessExpression checks
    if (ts.isPropertyAccessExpression(node)) {
      const recv = node.expression.getText(sourceFile);
      const prop = node.name.text;
      if (
        WINDOW_LIKE_RECEIVERS.has(recv) &&
        BROWSER_STORAGE_GLOBALS.has(prop)
      ) {
        addViolation(
          "R13",
          node,
          `Browser storage API "${recv}.${prop}" is forbidden.`,
        );
      }
      if (recv === "document" && prop === "cookie") {
        addViolation("R13", node, "document.cookie is forbidden.");
      }
      if (
        prop === "files" &&
        /(?:dataTransfer|clipboardData)$/i.test(recv)
      ) {
        addViolation(
          "R14",
          node,
          `${recv}.files access in renderer is forbidden by ADR-011.`,
        );
      }
    }
    if (ts.isElementAccessExpression(node) && node.argumentExpression) {
      const recv = node.expression.getText(sourceFile);
      if (ts.isStringLiteralLike(node.argumentExpression)) {
        const key = node.argumentExpression.text;
        if (BROWSER_STORAGE_GLOBALS.has(key)) {
          addViolation(
            "R13",
            node,
            `Computed browser storage access ["${key}"] is forbidden.`,
          );
        }
        if (recv === "document" && key === "cookie") {
          addViolation("R13", node, 'document["cookie"] is forbidden.');
        }
        if (key === "FileReader") {
          addViolation(
            "R14",
            node,
            'Computed ["FileReader"] access is forbidden by ADR-011.',
          );
        }
        if (
          key === "files" &&
          /(?:dataTransfer|clipboardData)$/i.test(recv)
        ) {
          addViolation(
            "R14",
            node,
            `${recv}["files"] access in renderer is forbidden by ADR-011.`,
          );
        }
      }
    }

    // R14: "mygo:file-drop" string literal anywhere
    if (ts.isStringLiteralLike(node) && node.text === "mygo:file-drop") {
      addViolation(
        "R14",
        node,
        '"mygo:file-drop" renderer event listener is forbidden by ADR-011.',
      );
    }

    // R15: JSX text children & direct JSX expression children
    if (ts.isJsxText(node)) {
      if (node.text.trim().length > 0) {
        pushUserCopySpan({ text: node.text, node });
      }
    } else if (
      ts.isJsxExpression(node) &&
      node.expression &&
      (ts.isJsxElement(node.parent) || ts.isJsxFragment(node.parent))
    ) {
      collectUserCopyFromExpr(node.expression);
    }

    // R15: toast.*(...) calls
    if (
      ts.isCallExpression(node) &&
      ts.isPropertyAccessExpression(node.expression) &&
      ts.isIdentifier(node.expression.expression) &&
      node.expression.expression.text === "toast"
    ) {
      for (const arg of node.arguments) {
        collectUserCopyFromExpr(arg);
      }
    }

    // R15: *_COPY / *_LABELS / REASON_MESSAGES / LENS_OPTIONS / NEXUS_CABINS declarations
    if (
      ts.isVariableDeclaration(node) &&
      ts.isIdentifier(node.name) &&
      node.initializer &&
      USER_COPY_DECL_NAME_RE.test(node.name.text)
    ) {
      collectUserCopyFromExpr(node.initializer);
    }

    // R15: return statements inside describe*Error / format*Label copy functions
    if (
      (ts.isFunctionDeclaration(node) ||
        (ts.isVariableDeclaration(node) &&
          node.initializer &&
          (ts.isArrowFunction(node.initializer) ||
            ts.isFunctionExpression(node.initializer)))) &&
      node.name &&
      ts.isIdentifier(node.name) &&
      USER_COPY_FN_NAME_RE.test(node.name.text)
    ) {
      const fnNode = ts.isFunctionDeclaration(node) ? node : node.initializer;
      const scanReturns = (n) => {
        if (
          n !== fnNode &&
          (ts.isFunctionDeclaration(n) ||
            ts.isFunctionExpression(n) ||
            ts.isArrowFunction(n))
        ) {
          return;
        }
        if (ts.isReturnStatement(n) && n.expression) {
          collectUserCopyFromExpr(n.expression);
        }
        ts.forEachChild(n, scanReturns);
      };
      if (fnNode.body) {
        if (ts.isBlock(fnNode.body)) {
          scanReturns(fnNode.body);
        } else {
          collectUserCopyFromExpr(fnNode.body);
        }
      }
    }

    ts.forEachChild(node, (child) => walk(child, nextBorderDepth));
  };

  walk(sourceFile, 0);

  // R15: evaluate collected user-visible copy spans against forbidden-terms.json
  for (const { text, node } of userCopySpans) {
    const hits = findForbiddenTermsInUserText(text);
    if (hits.length > 0) {
      const uniq = Array.from(new Set(hits));
      addViolation(
        "R15",
        node,
        `Forbidden internal/theatrical jargon [${uniq.join(", ")}] in user-visible copy "${text.trim().slice(0, 80)}".`,
      );
    }
  }

  // Evaluate collected class spans against class-token rules
  for (const { text, node } of classSpans) {
    if (ARBITRARY_FONT_SIZE_RE.test(text)) {
      addViolation(
        "R01",
        node,
        `Arbitrary font-size class in "${text}" is forbidden; use semantic typography tokens.`,
      );
    }
    if (BARE_TEXT_SCALE_RE.test(text)) {
      addViolation(
        "R02",
        node,
        `Bare Tailwind text scale in "${text}" is forbidden; use Design System 2.0 typography classes.`,
      );
    }
    if (ARBITRARY_RADIUS_RE.test(text) || ARBITRARY_SHADOW_RE.test(text)) {
      addViolation(
        "R03",
        node,
        `Arbitrary radius or shadow class in "${text}" is forbidden; use radius/elevation tokens.`,
      );
    }
    if (HARDCODED_DURATION_RE.test(text)) {
      addViolation(
        "R04",
        node,
        `Hardcoded duration-N class in "${text}" is forbidden; use duration-[var(--dur-*)].`,
      );
    }
    if (MANUAL_FOCUS_RING_RE.test(text)) {
      addViolation(
        "R05",
        node,
        `focus:ring* in "${text}" is forbidden; use focus-visible:ring-*.`,
      );
    }
    if (isTsx && RAW_COLOR_CLASS_RE.test(text)) {
      addViolation(
        "R07",
        node,
        `Raw arbitrary color literal in "${text}" is forbidden; use semantic OKLCH CSS tokens.`,
      );
    }
    if (
      POINTER_CURSOR_RE.test(text) &&
      !POINTER_ALLOWED_FILE_RE.test(displayPath)
    ) {
      addViolation(
        "R08",
        node,
        `cursor-pointer in "${text}" is forbidden on desktop controls (only ExternalLink is exempted).`,
      );
    }
    if (
      TERRACOTTA_BG_RE.test(text) &&
      !ACCENT_ALLOWED_FILE_RE.test(displayPath)
    ) {
      addViolation(
        "R10",
        node,
        `Terracotta accent fill in "${text}" exceeds 3-slot brand quota (brand-mark, primary button, top-bar).`,
      );
    }
  }

  violations.sort((a, b) => a.line - b.line || a.column - b.column);
  return violations;
}

function parseOklch(raw) {
  const m = raw
    .trim()
    .match(
      /^oklch\(\s*([0-9.]+)(%?)\s+([0-9.]+)\s+([0-9.]+)(?:deg)?(?:\s*\/\s*[0-9.%]+)?\s*\)$/i,
    );
  if (!m) return null;
  const lNum = Number(m[1]);
  const lightness = m[2] === "%" ? lNum / 100 : lNum;
  const chroma = Number(m[3]);
  const hue = Number(m[4]);
  if (Number.isNaN(lightness) || Number.isNaN(chroma) || Number.isNaN(hue)) {
    return null;
  }
  return { lightness, chroma, hue };
}

export function auditGlobalsCss(cssText, filePath = "src/styles/globals.css") {
  const displayPath = normalizePath(filePath);
  const violations = [];
  const lines = cssText.split(/\r?\n/);

  lines.forEach((line, idx) => {
    if (/\.brand-canvas-glow\b/.test(line)) {
      violations.push({
        ruleId: "R07",
        file: displayPath,
        line: idx + 1,
        column: 1,
        message:
          ".brand-canvas-glow warm mud radial glow is abolished in Design System 2.0.",
      });
    }
  });

  // Extract .dark { ... } blocks and inspect --bg-* elevation tokens
  const darkBlockRegex = /\.dark\s*\{([\s\S]*?)\}/g;
  const darkVars = new Map();
  let match;
  while ((match = darkBlockRegex.exec(cssText)) !== null) {
    const blockBody = match[1];
    const blockStartLine =
      cssText.slice(0, match.index).split(/\r?\n/).length;
    const blockLines = blockBody.split(/\r?\n/);
    blockLines.forEach((bLine, offset) => {
      const varMatch = bLine.match(/^\s*(--bg-[\w-]+)\s*:\s*([^;]+);/);
      if (varMatch) {
        darkVars.set(varMatch[1], {
          value: varMatch[2].trim(),
          line: blockStartLine + offset,
        });
      }
    });
  }

  const ELEVATION_LADDER = [
    "--bg-well",
    "--bg-rail",
    "--bg-canvas",
    "--bg-surface",
    "--bg-raised",
    "--bg-sheet",
    "--bg-popover",
  ];

  // Check dark neutral chroma <= 0.006 on all neutral --bg-* tokens
  for (const name of ELEVATION_LADDER) {
    const entry = darkVars.get(name);
    if (!entry) {
      violations.push({
        ruleId: "R07",
        file: displayPath,
        line: 1,
        column: 1,
        message: `Missing required dark elevation token "${name}" in .dark block.`,
      });
      continue;
    }
    const parsed = parseOklch(entry.value);
    if (!parsed) {
      violations.push({
        ruleId: "R07",
        file: displayPath,
        line: entry.line,
        column: 1,
        message: `Dark elevation token "${name}" must use explicit oklch(...) syntax (got "${entry.value}").`,
      });
      continue;
    }
    if (parsed.chroma > 0.006) {
      violations.push({
        ruleId: "R07",
        file: displayPath,
        line: entry.line,
        column: 1,
        message: `Dark neutral token "${name}" chroma ${parsed.chroma} exceeds 0.006 warm-mud threshold.`,
      });
    }
  }

  // Enforce strict monotonic lightness L-1 < L0 < L1 < L2 < L2.5 < L2.8 < L3
  let prev = null;
  for (const name of ELEVATION_LADDER) {
    const entry = darkVars.get(name);
    const parsed = entry ? parseOklch(entry.value) : null;
    if (!parsed) continue;
    if (prev && !(parsed.lightness > prev.lightness)) {
      violations.push({
        ruleId: "R07",
        file: displayPath,
        line: entry.line,
        column: 1,
        message: `Dark elevation lightness must strictly increase: ${name} (${parsed.lightness.toFixed(4)}) <= ${prev.name} (${prev.lightness.toFixed(4)}).`,
      });
    }
    prev = { name, lightness: parsed.lightness };
  }

  violations.sort((a, b) => a.line - b.line || a.column - b.column);
  return violations;
}

const REQUIRED_TW_MERGE_TEXT_TOKENS = Object.freeze([
  "micro",
  "caption",
  "meta",
  "ui",
  "control",
  "body",
  "reading",
  "section",
  "title-sm",
  "title",
  "page",
  "kpi",
  "display",
]);

const REQUIRED_TW_MERGE_SHADOW_TOKENS = Object.freeze([
  "well",
  "raised",
  "overlay",
  "modal",
  "focus",
]);

function findObjectPropertyExpr(objExpr, propName) {
  if (!objExpr || !ts.isObjectLiteralExpression(objExpr)) return null;
  for (const prop of objExpr.properties) {
    if (
      ts.isPropertyAssignment(prop) &&
      getPropertyNameText(prop.name) === propName
    ) {
      return prop.initializer;
    }
  }
  return null;
}

function collectStringArrayElements(expr) {
  const out = new Set();
  if (!expr || !ts.isArrayLiteralExpression(expr)) return out;
  for (const el of expr.elements) {
    if (ts.isStringLiteralLike(el)) {
      out.add(el.text);
    }
  }
  return out;
}

export function auditTailwindMergeTokens(
  sourceText,
  filePath = "src/lib/utils.ts",
) {
  const displayPath = normalizePath(filePath);
  const sourceFile = ts.createSourceFile(
    displayPath,
    sourceText,
    ts.ScriptTarget.Latest,
    true,
    ts.ScriptKind.TS,
  );
  const violations = [];
  const addViolation = (ruleId, nodeOrPos, message) => {
    const { line, column } = posOf(sourceFile, nodeOrPos);
    violations.push({
      ruleId,
      file: displayPath,
      line,
      column,
      message,
    });
  };

  let mergeCall = null;
  const findCall = (node) => {
    if (mergeCall) return;
    if (
      ts.isCallExpression(node) &&
      ts.isIdentifier(node.expression) &&
      node.expression.text === "extendTailwindMerge"
    ) {
      mergeCall = node;
      return;
    }
    ts.forEachChild(node, findCall);
  };
  findCall(sourceFile);

  if (!mergeCall) {
    addViolation(
      "R02",
      0,
      "src/lib/utils.ts must configure extendTailwindMerge with custom typography and shadow tokens.",
    );
    return violations;
  }

  const configArg = mergeCall.arguments[0];
  const extendObj = findObjectPropertyExpr(configArg, "extend");
  const themeObj = findObjectPropertyExpr(extendObj, "theme");
  const textExpr = findObjectPropertyExpr(themeObj, "text");
  const shadowExpr = findObjectPropertyExpr(themeObj, "shadow");

  const registeredText = collectStringArrayElements(textExpr);
  const registeredShadow = collectStringArrayElements(shadowExpr);

  for (const token of REQUIRED_TW_MERGE_TEXT_TOKENS) {
    if (!registeredText.has(token)) {
      addViolation(
        "R02",
        textExpr ?? mergeCall,
        `extendTailwindMerge theme.text is missing custom typography token "${token}".`,
      );
    }
  }
  for (const token of REQUIRED_TW_MERGE_SHADOW_TOKENS) {
    if (!registeredShadow.has(token)) {
      addViolation(
        "R03",
        shadowExpr ?? mergeCall,
        `extendTailwindMerge theme.shadow is missing custom shadow token "${token}".`,
      );
    }
  }

  violations.sort((a, b) => a.line - b.line || a.column - b.column);
  return violations;
}

function listProductionSourceFiles(srcRoot) {
  return readdirSync(srcRoot, { recursive: true, withFileTypes: true })
    .filter((entry) => {
      if (!entry.isFile()) return false;
      if (!entry.name.endsWith(".ts") && !entry.name.endsWith(".tsx")) {
        return false;
      }
      if (
        entry.name.endsWith(".test.ts") ||
        entry.name.endsWith(".test.tsx") ||
        entry.name.endsWith(".d.ts")
      ) {
        return false;
      }
      return true;
    })
    .map((entry) => join(entry.parentPath ?? entry.path, entry.name))
    .filter((file) => {
      const [topLevel] = relative(srcRoot, file).split(sep);
      return !EXCLUDED_TOP_DIRS.has(topLevel);
    })
    .sort();
}

export function runTasteGate(
  frontendRoot = join(dirname(fileURLToPath(import.meta.url)), ".."),
) {
  const srcRoot = join(frontendRoot, "src");
  const globalsCssPath = join(srcRoot, "styles", "globals.css");
  const allViolations = [];

  if (existsSync(globalsCssPath)) {
    const cssText = readFileSync(globalsCssPath, "utf8");
    allViolations.push(
      ...auditGlobalsCss(cssText, relative(frontendRoot, globalsCssPath)),
    );
  } else {
    allViolations.push({
      ruleId: "R07",
      file: "src/styles/globals.css",
      line: 1,
      column: 1,
      message: "globals.css not found.",
    });
  }

  const utilsTsPath = join(srcRoot, "lib", "utils.ts");
  if (existsSync(utilsTsPath)) {
    const utilsText = readFileSync(utilsTsPath, "utf8");
    allViolations.push(
      ...auditTailwindMergeTokens(utilsText, relative(frontendRoot, utilsTsPath)),
    );
  } else {
    allViolations.push({
      ruleId: "R02",
      file: "src/lib/utils.ts",
      line: 1,
      column: 1,
      message: "src/lib/utils.ts not found.",
    });
  }

  const files = listProductionSourceFiles(srcRoot);
  for (const file of files) {
    const rel = relative(frontendRoot, file);
    const content = readFileSync(file, "utf8");
    allViolations.push(...auditSourceCode(content, rel));
  }

  return {
    scannedFiles: files.length,
    violations: allViolations,
  };
}

const isCliEntry =
  process.argv[1] &&
  import.meta.url === pathToFileURL(process.argv[1]).href;

if (isCliEntry) {
  const { scannedFiles, violations } = runTasteGate();
  if (violations.length > 0) {
    console.error(
      `\ntaste-gate FAILED with ${violations.length} violation(s) across ${scannedFiles} production source files:`,
    );
    for (const v of violations) {
      console.error(`  [${v.ruleId}] ${v.file}:${v.line}:${v.column} — ${v.message}`);
    }
    process.exit(1);
  }
  console.log(
    `taste-gate PASSED (15 AST + OKLCH rules, 0 violations across ${scannedFiles} production files).`,
  );
}
