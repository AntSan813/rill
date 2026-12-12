import { useId } from "react";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { formatChoices, formats } from "@/lib/formats";
import type { CurationSettings, Host } from "@/lib/models";
import "./format-choices.css";

export type FormatChoicesValue = Pick<CurationSettings, "allowed_formats" | "narrator_host_id">;

export function FormatChoices({ value, onChange, hosts, disabled = false }: {
  value: FormatChoicesValue;
  onChange: (value: FormatChoicesValue) => void;
  hosts: Host[];
  disabled?: boolean;
}) {
  const id = useId();
  const allowed = value.allowed_formats || [];
  const oneVoice = allowed.some(format => formats[format]?.oneVoice);
  const narratorID = hosts.find(host => host.id === value.narrator_host_id)?.id || hosts[0]?.id;
  return <div className="format-choices">
    <fieldset className="form-section" aria-labelledby={`${id}-heading`} disabled={disabled}>
      <h3 id={`${id}-heading`}>Formats <small>{allowed.length} selected</small></h3>
      <div className="station-format-choices">
        {formatChoices.map(([format, detail]) => <label className="form-choice" key={format}>
          <input type="checkbox" aria-label={detail.label} aria-describedby={`${id}-${format}-help`} checked={allowed.includes(format)} onChange={event => onChange({ ...value, allowed_formats: event.target.checked ? [...allowed, format] : allowed.filter(item => item !== format) })} />
          <span>{detail.label}<small id={`${id}-${format}-help`}>{detail.help}</small></span>
        </label>)}
      </div>
    </fieldset>
    {oneVoice && <div className="form-field">
      <label htmlFor={`${id}-narrator`}>Narrator for one-voice formats</label>
      <Select value={narratorID} disabled={disabled || !hosts.length} onValueChange={narrator_host_id => onChange({ ...value, narrator_host_id })}>
        <SelectTrigger id={`${id}-narrator`}><SelectValue /></SelectTrigger>
        <SelectContent>{hosts.map(host => <SelectItem key={host.id} value={host.id}>{host.name}</SelectItem>)}</SelectContent>
      </Select>
    </div>}
  </div>;
}
