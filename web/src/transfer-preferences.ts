export type TransferPreferences = {
  sendConfirm: boolean;
  receiveConfirm: boolean;
  requirePQ: boolean;
  scrambledCode: boolean;
};

const cookieName = "croc-web-transfer-preferences";

export function readTransferPreferences(): TransferPreferences {
  const defaults = { sendConfirm: false, receiveConfirm: false, requirePQ: false, scrambledCode: false };
  try {
    const cookie = document.cookie.split(";").map(part => part.trim())
      .find(part => part.startsWith(`${cookieName}=`));
    if (!cookie) return defaults;
    const saved = JSON.parse(decodeURIComponent(cookie.slice(cookieName.length + 1)));
    for (const key of Object.keys(defaults) as (keyof TransferPreferences)[]) {
      defaults[key] = saved?.[key] === true;
    }
  } catch {
    // Preferences are optional when cookies are unavailable or invalid.
  }
  return defaults;
}

export function rememberTransferPreference(key: keyof TransferPreferences, value: boolean) {
  try {
    const preferences = { ...readTransferPreferences(), [key]: value };
    document.cookie = `${cookieName}=${encodeURIComponent(JSON.stringify(preferences))}; Path=/; Max-Age=31536000; SameSite=Lax${location.protocol === "https:" ? "; Secure" : ""}`;
  } catch {
    // Changing an option still works when the browser blocks cookies.
  }
}
