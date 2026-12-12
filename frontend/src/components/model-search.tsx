import { useEffect, useId, useRef, useState } from "react";
import { Popover } from "radix-ui";
import { CaretDown, Check, MagnifyingGlass } from "@phosphor-icons/react";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { useAIPickerBoundary } from "@/components/ai-picker";
import type { ModelChoice, ProviderChoice } from "@/lib/model-settings-api";

const identity = (choice: ModelChoice) => JSON.stringify([choice.provider, choice.model]);
const dollars = (amount: number) => `$${amount.toLocaleString("en-US", { maximumFractionDigits: 6 })}`;
export const modelPrice = (choice: ModelChoice) => choice.rate
  ? `${dollars(choice.rate.input_per_million)} in · ${dollars(choice.rate.output_per_million)} out / 1M tokens`
  : choice.rate_known === false ? "Price needed" : "";

export function ModelSearch({ label, selected, selectedLabel: triggerLabel, catalog, providers, disabled, inherited, custom, onSelect }: {
  label: string; selected: string; selectedLabel?: string; catalog: ModelChoice[]; providers: ProviderChoice[]; disabled: boolean; inherited: boolean; custom: boolean; onSelect: (value: string) => void;
}) {
  const [open, setOpen] = useState(false), [query, setQuery] = useState(""), [highlighted, setHighlighted] = useState("");
  const listID = useId(), search = useRef<HTMLInputElement>(null), list = useRef<HTMLDivElement>(null);
  const collisionBoundary = useAIPickerBoundary();
  const matches = (text: string) => text.toLocaleLowerCase().includes(query.trim().toLocaleLowerCase());
  const groups = providers.map(provider => ({ ...provider, choices: catalog.filter(choice => choice.provider === provider.provider && matches(`${provider.label} ${choice.label} ${choice.model}`)) })).filter(group => group.choices.length);
  const options = [
    ...(inherited && matches("Same as default") ? [{ id: "default", label: "Same as default", disabled: false }] : []),
    ...groups.flatMap(group => group.choices.map(choice => ({ id: identity(choice), label: choice.label, disabled: !choice.ready, choice }))),
    ...(custom && matches("Custom model model ID") ? [{ id: "custom", label: "Custom model…", disabled: !providers.some(provider => provider.ready && !["preview", "none"].includes(provider.provider)) }] : []),
  ];
  const available = options.filter(option => !option.disabled);
  const optionID = (value: string) => `${listID}-${encodeURIComponent(value)}`;
  const selectedLabel = triggerLabel || (selected === "default" ? "Same as default" : selected === "custom" ? "Custom model…" : catalog.find(choice => identity(choice) === selected)?.label || "Choose a model");
  const choose = (value: string) => { onSelect(value); setOpen(false); };
  useEffect(() => {
    if (!open) return;
    setHighlighted(options.find(option => option.id === selected)?.id || available[0]?.id || "");
  }, [open, query, selected]);
  useEffect(() => {
    if (!open || !highlighted) return;
    const frame = requestAnimationFrame(() => list.current?.querySelector(`[id="${CSS.escape(optionID(highlighted))}"]`)?.scrollIntoView({ block: "nearest" }));
    return () => cancelAnimationFrame(frame);
  }, [open, highlighted]);
  const renderOption = (option: typeof options[number]) => {
    const choice = "choice" in option ? option.choice : undefined;
    const reason = choice && !choice.ready ? (/pric/i.test(choice.unavailable_reason || "") ? "Price needed" : "Needs a key") : "";
    return <button type="button" role="option" key={option.id} id={optionID(option.id)} aria-label={`${option.label}${reason ? ` · ${reason}` : ""}`} aria-selected={selected === option.id} disabled={option.disabled} tabIndex={-1} data-highlighted={highlighted === option.id || undefined} onPointerMove={() => { if (!option.disabled) setHighlighted(option.id); }} onClick={() => choose(option.id)}>
      <span><strong title={choice?.model || option.label}>{option.label}</strong>{choice && <small>{[modelPrice(choice), reason && reason !== modelPrice(choice) && reason].filter(Boolean).join(" · ")}</small>}</span>{selected === option.id && <Check aria-hidden="true" />}
    </button>;
  };
  return <Popover.Root open={open} onOpenChange={next => { setOpen(next); if (next) setQuery(""); }}>
    <Popover.Trigger asChild><Button type="button" variant="outline" className="system-model-trigger voice-select-trigger" role="combobox" aria-label={`${label} model`} aria-haspopup="listbox" aria-expanded={open} aria-controls={listID} disabled={disabled} title={selectedLabel} onKeyDown={event => { if (["ArrowDown", "ArrowUp"].includes(event.key)) { event.preventDefault(); setQuery(""); setOpen(true); } else if (event.key.length === 1 && !event.ctrlKey && !event.metaKey && event.key !== " ") { event.preventDefault(); setQuery(event.key); setOpen(true); } }}><span>{selectedLabel}</span><CaretDown aria-hidden="true" /></Button></Popover.Trigger>
    <Popover.Portal><Popover.Content className="system-model-search" align="start" sideOffset={6} collisionBoundary={collisionBoundary} collisionPadding={8} onOpenAutoFocus={event => { event.preventDefault(); search.current?.focus(); }}>
      <div className="system-model-search-field"><MagnifyingGlass aria-hidden="true" /><Input ref={search} type="search" aria-label={`Search ${label.toLowerCase()} models`} aria-controls={listID} aria-activedescendant={highlighted ? optionID(highlighted) : undefined} value={query} onChange={event => setQuery(event.target.value)} onKeyDown={event => {
        if (event.key === "Enter") { event.preventDefault(); if (available.some(option => option.id === highlighted)) choose(highlighted); }
        else if (["ArrowDown", "ArrowUp", "Home", "End"].includes(event.key)) {
          event.preventDefault();
          let id = event.key === "Home" ? available[0]?.id || "" : event.key === "End" ? available.at(-1)?.id || "" : "";
          if (event.key === "ArrowDown" || event.key === "ArrowUp") {
            const direction = event.key === "ArrowDown" ? 1 : -1, current = options.findIndex(option => option.id === highlighted);
            const start = current >= 0 ? current : direction === 1 ? -1 : 0;
            for (let distance = 1; distance <= options.length; distance++) {
              const option = options[(start + direction * distance + options.length) % options.length];
              if (!option.disabled) { id = option.id; break; }
            }
          }
          setHighlighted(id);
          list.current?.querySelector(`[id="${CSS.escape(optionID(id))}"]`)?.scrollIntoView({ block: "nearest" });
        }
      }} placeholder="Search models or providers" autoComplete="off" /></div>
      <div className="system-model-options" role="listbox" id={listID} aria-label={`${label} models`} ref={list}>
        {options.filter(option => option.id === "default").map(renderOption)}
        {groups.map(group => <div role="group" aria-label={group.label} key={group.provider}>{group.choices.length > 1 && <div className="system-model-group-label" aria-hidden="true">{group.label}</div>}{options.filter(option => "choice" in option && option.choice.provider === group.provider).map(renderOption)}</div>)}
        {options.filter(option => option.id === "custom").map(renderOption)}
        {!options.length && <p className="system-model-empty">No matching models.</p>}
      </div>
    </Popover.Content></Popover.Portal>
  </Popover.Root>;
}
