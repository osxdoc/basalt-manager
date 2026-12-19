import { GetLanguage, SetLanguage } from "../wailsjs/go/main/App";

// Known before any other module runs, so texts can stand in constants.
export const lang = await GetLanguage().catch(() => "en");
document.documentElement.lang = lang;

// Every text stands next to its translation: tr("English", "Deutsch").
export const tr = (en, de) => (lang === "de" ? de : en);

// Stores the choice and draws everything anew; the log survives the reload.
export async function switchLanguage(next, logs) {
  await SetLanguage(next);
  sessionStorage.setItem("logs", JSON.stringify(logs));
  location.reload();
}

export function keptLogs() {
  const logs = JSON.parse(sessionStorage.getItem("logs") || "[]");
  sessionStorage.removeItem("logs");
  return logs;
}
