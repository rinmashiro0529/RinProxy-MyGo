export interface TasteViolation {
  readonly ruleId: string;
  readonly file: string;
  readonly line: number;
  readonly column: number;
  readonly message: string;
}

export interface TasteGateResult {
  readonly scannedFiles: number;
  readonly violations: TasteViolation[];
}

export const RULE_IDS: readonly string[];

export function auditSourceCode(
  sourceText: string,
  filePath?: string,
): TasteViolation[];

export function auditGlobalsCss(
  cssText: string,
  filePath?: string,
): TasteViolation[];

export function runTasteGate(frontendRoot?: string): TasteGateResult;
