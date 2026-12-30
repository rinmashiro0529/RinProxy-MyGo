/**
 * Tiny subsequence matcher for the command palette (Chinese + English).
 *
 * Scoring favours, in order: exact prefix, contiguous substring, consecutive
 * runs, matches at the start of a word, and earlier first matches. Case-insensitive; whitespace in the
 * query is ignored. Iterates by code point so CJK and surrogate pairs are safe.
 */

export interface FuzzyMatch {
  readonly score: number;
  /** Code-point indices in the target that matched, ascending. */
  readonly indices: readonly number[];
}

const WORD_SEPARATORS = new Set([" ", "-", "_", "/", ".", "·", ":", "：", "(", "（", "|"]);

function isWordStart(chars: readonly string[], index: number): boolean {
  if (index === 0) {
    return true;
  }
  const prev = chars[index - 1]!;
  const cur = chars[index]!;
  if (WORD_SEPARATORS.has(prev)) {
    return true;
  }
  // camelCase boundary: "gptCodex" -> "C"
  return prev === prev.toLowerCase() && cur !== cur.toLowerCase();
}

function scoreIndices(chars: readonly string[], indices: readonly number[]): number {
  let score = 0;
  for (let i = 0; i < indices.length; i += 1) {
    const idx = indices[i]!;
    score += 1;
    if (i > 0 && indices[i - 1] === idx - 1) {
      score += 5;
    }
    if (idx === 0) {
      score += 8;
    } else if (isWordStart(chars, idx)) {
      score += 4;
    }
  }
  // Prefer matches that start early; equal scores keep the caller's declared order.
  score -= (indices[0] ?? 0) * 0.1;
  return score;
}

export function fuzzyMatch(query: string, target: string): FuzzyMatch | null {
  const q = Array.from(query.toLowerCase().replace(/\s+/g, ""));
  if (q.length === 0) {
    return { score: 0, indices: [] };
  }
  const original = Array.from(target);
  const t = original.map((c) => c.toLowerCase());
  if (q.length > t.length) {
    return null;
  }

  const joinedQuery = q.join("");
  const substringAt = t.join("").indexOf(joinedQuery);
  if (substringAt >= 0) {
    // Convert UTF-16 offset of the joined lowercase string back to a code-point index.
    const startIndex = Array.from(t.join("").slice(0, substringAt)).length;
    const indices = q.map((_, i) => startIndex + i);
    const bonus = startIndex === 0 ? 15 : 10;
    return { score: scoreIndices(original, indices) + bonus, indices };
  }

  const indices: number[] = [];
  let qi = 0;
  for (let ti = 0; ti < t.length && qi < q.length; ti += 1) {
    if (t[ti] === q[qi]) {
      indices.push(ti);
      qi += 1;
    }
  }
  if (qi < q.length) {
    return null;
  }
  return { score: scoreIndices(original, indices), indices };
}

/** Best score across several searchable fields (label, keywords…); `null` if none match. */
export function fuzzyScore(query: string, fields: readonly string[]): number | null {
  let best: number | null = null;
  for (const field of fields) {
    const match = fuzzyMatch(query, field);
    if (match && (best === null || match.score > best)) {
      best = match.score;
    }
  }
  return best;
}

/** Filters and sorts by descending score; ties keep input order. Empty query keeps everything. */
export function fuzzyFilter<T>(
  items: readonly T[],
  query: string,
  fields: (item: T) => readonly string[],
): T[] {
  if (!query.trim()) {
    return [...items];
  }
  return items
    .map((item, order) => ({ item, order, score: fuzzyScore(query, fields(item)) }))
    .filter((entry): entry is { item: T; order: number; score: number } => entry.score !== null)
    .sort((a, b) => b.score - a.score || a.order - b.order)
    .map((entry) => entry.item);
}
