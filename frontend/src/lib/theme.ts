import { localSetting } from "@/lib/local-setting";

export type Theme = "dark" | "light" | "system";

const setting = localSetting<Theme>("finalfm.theme", ["dark", "light", "system"], "dark");
const media = matchMedia("(prefers-color-scheme: dark)");

function apply() {
  const theme = setting.get();
  const dark = theme === "dark" || (theme === "system" && media.matches);
  document.documentElement.classList.toggle("dark", dark);
  document.documentElement.classList.toggle("light", !dark);
  document.documentElement.style.colorScheme = dark ? "dark" : "light";
  document.querySelector('meta[name="theme-color"]')?.setAttribute("content", dark ? "#1b1422" : "#fbf7fb");
}

apply();
media.addEventListener("change", apply);
setting.subscribe(apply);

export const setTheme = setting.set;
export const useTheme = setting.useValue;
