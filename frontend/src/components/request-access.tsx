import { useEffect, useId, useRef, useState, type FormEvent } from "react";
import { Check, WarningCircle } from "@phosphor-icons/react";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Loader } from "@/components/loader";
import { SuccessIcon } from "@/components/success-icon";
import "./request-access.css";

export function RequestAccess() {
  const id = useId();
  const [email, setEmail] = useState(""), [website, setWebsite] = useState("");
  const [working, setWorking] = useState(false), [success, setSuccess] = useState(0), [error, setError] = useState("");
  const pending = useRef<AbortController | null>(null);
  useEffect(() => () => { pending.current?.abort(); pending.current = null; }, []);
  const submit = async (event: FormEvent) => {
    event.preventDefault();
    if (pending.current || success) return;
    const controller = new AbortController(); pending.current = controller;
    const timeout = window.setTimeout(() => controller.abort(), 15_000);
    setWorking(true); setError("");
    try {
      const response = await fetch("/v1/auth/access-requests", { method: "POST", credentials: "same-origin", headers: { "Content-Type": "application/json" }, body: JSON.stringify({ email: email.trim(), website }), signal: controller.signal });
      if (!response.ok) throw new Error(response.status === 429 ? "Please wait a moment before trying again." : "We couldn’t send your request. Please try again.");
      if (!controller.signal.aborted) setSuccess(value => value + 1);
    } catch (error) {
      // An unmounted form must never update the replacement screen.
      if (pending.current === controller) setError(error instanceof Error && error.name !== "AbortError" ? error.message : "We couldn’t send your request. Please try again.");
    } finally {
      window.clearTimeout(timeout);
      if (pending.current === controller) { pending.current = null; setWorking(false); }
    }
  };
  return <><p className="request-access-success" role="status" style={{ display: success ? undefined : "none" }}><SuccessIcon success={success}><Check /></SuccessIcon>Thanks. We'll email you an invitation.</p>
  {!success && <form className="request-access-form" aria-label="Request access" onSubmit={event => void submit(event)}>
    <label htmlFor={`${id}-email`}>Email</label>
    <Input id={`${id}-email`} name="email" type="email" autoComplete="email" autoCapitalize="none" spellCheck={false} maxLength={254} required placeholder="you@example.com" value={email} disabled={working} onChange={event => { setEmail(event.target.value); setError(""); }} />
    <div className="request-access-honeypot" aria-hidden="true"><label htmlFor={`${id}-website`}>Website</label><input id={`${id}-website`} name="website" tabIndex={-1} autoComplete="off" value={website} onChange={event => setWebsite(event.target.value)} /></div>
    {error && <p className="request-access-error" role="alert"><WarningCircle />{error}</p>}
    <Button type="submit" disabled={working}>{working && <Loader />}{working ? "Sending…" : "Request access"}</Button>
  </form>}</>;
}
