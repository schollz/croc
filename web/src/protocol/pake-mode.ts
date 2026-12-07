export type PakeMode = "auto" | "spake2" | "pq";
export const PQ_VERSION = 3;
export const PQ_SUITE = "cpaceoquake-p384-mlbuaskem1024";
export const PQ_NONCE_SIZE = 32;
export const PQ_SUPPORT = "pake-pq-v3";
export function pakeMode(value?: PakeMode): PakeMode {
  if (value === undefined || value === "auto") return "auto";
  if (value === "spake2" || value === "pq") return value;
  throw new Error("Unsupported PAKE mode (choose auto, spake2 or pq)");
}
export function requireTransferVersion(
  version: number | undefined,
  mode: PakeMode,
) {
  const accepted =
    mode === "auto"
      ? version === 2 || version === PQ_VERSION
      : version === (mode === "pq" ? PQ_VERSION : 2);
  if (!accepted)
    throw new Error(
      `PAKE mode mismatch or incompatible peer; local policy ${mode} (use --pake auto for compatibility)`,
    );
}
