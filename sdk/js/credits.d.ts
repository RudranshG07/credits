export declare const DEFAULT_BASE: string;
export type Grade = "A" | "B" | "C" | "D" | "F";
export interface Score {
  resource: string;
  service?: string;
  grade: Grade;
  score: number;
  flags: string[];
  payers30?: number;
  reports?: { delivered: number; failed: number; wrong: number; tricked: number; payers: number };
  uptime?: { checks: number; up: number };
}
export declare class CreditsBlockedError extends Error {
  score: Score;
}
export declare function passes(grade: Grade, min?: Grade): boolean;
export declare function checkService(url: string, opts?: { base?: string; ttlMs?: number; fetchImpl?: typeof fetch }): Promise<Score>;
export declare function withCreditCheck(fetchImpl?: typeof fetch, opts?: { minGrade?: Grade; base?: string; failOpen?: boolean }): typeof fetch;
export declare function reportMessage(service: string, tx: string, result: "delivered" | "failed" | "wrong" | "tricked"): string;
export declare function report(
  r: { service: string; tx: string; result: "delivered" | "failed" | "wrong" | "tricked"; signature: string; network?: string },
  opts?: { base?: string; fetchImpl?: typeof fetch },
): Promise<{ report: unknown; score: Score }>;
