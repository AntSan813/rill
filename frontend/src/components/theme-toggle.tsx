import { DropdownMenu as Menu } from "radix-ui";
import { Check, Desktop, Moon, Sun } from "@phosphor-icons/react";
import { Button } from "@/components/ui/button";
import { setTheme, useTheme, type Theme } from "@/lib/theme";

const choices: { value: Theme; label: string; icon: typeof Sun }[] = [
  { value: "light", label: "Light", icon: Sun },
  { value: "dark", label: "Dark", icon: Moon },
  { value: "system", label: "Use system setting", icon: Desktop },
];

/** Appearance choices for any dropdown menu. */
export function ThemeChoices() {
  const theme = useTheme();
  return <>
    <Menu.Label className="theme-menu-label">Appearance</Menu.Label>
    <Menu.RadioGroup value={theme} onValueChange={value => setTheme(value as Theme)}>
      {choices.map(choice => <Menu.RadioItem className="theme-menu-item" key={choice.value} value={choice.value}>
        <choice.icon /><span>{choice.label}</span>
        <Menu.ItemIndicator><Check /></Menu.ItemIndicator>
      </Menu.RadioItem>)}
    </Menu.RadioGroup>
  </>;
}

/** Standalone appearance control for screens without the account menu, such as sign-in. */
export function ThemeToggle() {
  const theme = useTheme();
  const Icon = choices.find(choice => choice.value === theme)!.icon;
  return (
    <Menu.Root>
      <Menu.Trigger asChild>
        <Button variant="ghost" size="icon" aria-label="Color theme" title="Color theme"><Icon /></Button>
      </Menu.Trigger>
      <Menu.Portal>
        <Menu.Content className="theme-menu" sideOffset={8} align="end"><ThemeChoices /></Menu.Content>
      </Menu.Portal>
    </Menu.Root>
  );
}
