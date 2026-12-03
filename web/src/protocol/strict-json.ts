// Validate with the caller's JSON parser too. This scan preserves exact wire
// bytes and rejects even identical duplicate keys, including escaped names.
export function rejectDuplicateJSON(text: string) {
  const tokens = text.match(/"(?:[^"\\]|\\.)*"|[{}\[\]:,]/g) ?? [];
  const stack: Array<Set<string> | null> = [];
  for (let i = 0; i < tokens.length; i++) {
    const t = tokens[i];
    if (t === "{") stack.push(new Set());
    else if (t === "[") stack.push(null);
    else if (t === "}" || t === "]") stack.pop();
    else if (t.startsWith('"') && tokens[i + 1] === ":") {
      const keys = stack.at(-1);
      const key = JSON.parse(t) as string;
      if (keys?.has(key)) throw new Error("Duplicate JSON field");
      keys?.add(key);
    }
  }
}
export function strictJSON(text: string): unknown {
  rejectDuplicateJSON(text);
  return JSON.parse(text);
}

export function canonicalHandshakeFields(
  value: Record<string, unknown>,
  names: string[],
  binary: string[],
) {
  for (const name of Object.keys(value)) {
    if (names.some((n) => n.toLowerCase() === name.toLowerCase() && n !== name))
      throw new Error("Noncanonical handshake field name");
  }
  for (const name of binary) {
    const s = value[name];
    if (s === undefined || s === null) continue;
    if (typeof s !== "string" || btoa(atob(s)) !== s)
      throw new Error("Noncanonical handshake base64");
  }
}
