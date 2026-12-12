import { useEffect, useRef, useState, useSyncExternalStore, type ComponentProps, type FormEvent } from "react";
import { ArrowLeft, Check, WarningCircle } from "@phosphor-icons/react";
import { RequestAccess } from "@/components/request-access";
import { Loader } from "@/components/loader";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { ThemeToggle } from "@/components/theme-toggle";
import { RillMark, RillWordmark } from "@/components/brand";
import { isPublicPath, PublicSite } from "@/components/public-site";
import { readSharedLink } from "@/lib/share-links";
import { acceptInvitation, activeSession, authSnapshot, discoverSession, exchangeCode, requestPasswordRecovery, resetPassword, signIn, signOut, subscribeAuth, watchSession } from "@/lib/session";

type Entry = "request" | "sign-in" | "accept" | "forgot" | "reset" | "operator";
function consumeAccountLink(): { entry: Entry; token: string } {
  const fragment = new URLSearchParams(window.location.hash.slice(1));
  const invite = fragment.get("invite"), reset = fragment.get("reset");
  if (invite !== null || reset !== null) {
    window.history.replaceState(window.history.state, "", `${window.location.pathname}${window.location.search}`);
    return { entry: reset !== null ? "reset" : "accept", token: (reset ?? invite ?? "").slice(0, 512) };
  }
  return { entry: "sign-in", token: "" };
}
// Capture once before React StrictMode mounts. Secrets stay only in component
// memory and are removed from the URL before session discovery or app effects.
const initialLink = consumeAccountLink();
type AppRouterComponent = typeof import("@/router").default;

function AccountApp(props: ComponentProps<AppRouterComponent>) {
  const [Router, setRouter] = useState<AppRouterComponent | null>(null);
  const [failed, setFailed] = useState(false);
  useEffect(() => {
    let current = true;
    // Load the account bundle without a Suspense commit delay. Startup must
    // finish even when the page's clock is paused or heavily throttled.
    void import("@/router").then(module => {
      if (current) setRouter(() => module.default);
    }, () => { if (current) setFailed(true); });
    return () => { current = false; };
  }, []);
  if (Router) return <Router {...props} />;
  return <div className="auth-shell"><main className="auth-main">
    {failed ? <section className="auth-panel" role="alert"><h1>The app couldn’t finish loading.</h1><p>Reload to try again.</p><Button onClick={() => window.location.reload()}>Reload</Button></section>
      : <p className="auth-progress" role="status"><Loader />Opening your station</p>}
  </main></div>;
}

export function AuthGate() {
  const state = useSyncExternalStore(subscribeAuth, authSnapshot, authSnapshot);
  const [pathname, setPathname] = useState(window.location.pathname);
  const [entry, setEntry] = useState<Entry>(initialLink.entry);
  const [token, setToken] = useState(initialLink.token), [email, setEmail] = useState(""), [handle, setHandle] = useState("");
  const [password, setPassword] = useState(""), [confirmation, setConfirmation] = useState("");
  const [working, setWorking] = useState(false), [error, setError] = useState(""), [notice, setNotice] = useState("");
  const pending = useRef<AbortController | null>(null);
  const accountOpened = useRef(false);
  if (state.status === "ready" && activeSession(state.session)) accountOpened.current = true;
  useEffect(() => {
    initialLink.token = "";
    const fragment = () => {
      const link = consumeAccountLink();
      if (link.entry === "sign-in") return;
      pending.current?.abort(); setWorking(false); setEntry(link.entry); setToken(link.token); setPassword(""); setConfirmation(""); setError(""); setNotice("");
    };
    window.addEventListener("hashchange", fragment);
    const route = () => setPathname(window.location.pathname);
    window.addEventListener("popstate", route);
    void discoverSession(); const stopWatching = watchSession();
    return () => { stopWatching(); window.removeEventListener("hashchange", fragment); window.removeEventListener("popstate", route); };
  }, []);
  useEffect(() => () => pending.current?.abort(), []);
  const changeEntry = (next: Entry) => {
    pending.current?.abort();
    setWorking(false); setEntry(next); setToken(""); setPassword(""); setConfirmation(""); setError(""); setNotice("");
    if (next === "sign-in") {
      const currentPath = window.location.pathname;
      if (isPublicPath(currentPath) && !readSharedLink(currentPath, window.location.search)) {
        window.history.replaceState(window.history.state, "", "/sign-in"); setPathname("/sign-in");
      } else setPathname(currentPath);
    }
  };
  const submit = async (event: FormEvent) => {
    event.preventDefault();
    if (working) return;
    if ((entry === "accept" || entry === "reset") && password !== confirmation) { setError("The passwords do not match."); return; }
    if (entry === "accept" || entry === "reset") {
      if (Array.from(password).length < 15 || Array.from(password).length > 128 || new TextEncoder().encode(password).length > 512) { setError("Use a password with 15–128 characters, up to 512 bytes."); return; }
      if (entry === "accept" && !/^[A-Za-z0-9_-]{1,60}$/.test(handle.trim())) { setError("Use 1–60 English letters, numbers, underscores or hyphens for your public handle."); return; }
    }
    const controller = new AbortController(); pending.current = controller;
    setError(""); setNotice(""); setWorking(true);
    try {
      if (entry === "sign-in") await signIn(email, password, controller.signal);
      else if (entry === "operator") await exchangeCode(token, controller.signal);
      else if (entry === "accept") await acceptInvitation(token, handle, password, controller.signal);
      else if (entry === "forgot") {
        await requestPasswordRecovery(email, controller.signal);
        if (!controller.signal.aborted) setNotice("If this email can use password recovery, a link is on its way. Check your inbox.");
        return;
      } else {
        await resetPassword(token, password, controller.signal);
        if (!controller.signal.aborted) { setEntry("sign-in"); setNotice("Your password has been reset. Sign in with your email and new password."); }
      }
      if (!controller.signal.aborted) {
        setToken(""); setPassword(""); setConfirmation(""); setEntry("sign-in");
        if (entry !== "reset" && pathname === "/sign-in") { window.history.replaceState(window.history.state, "", "/"); setPathname("/"); }
      }
    } catch (error) { if (!controller.signal.aborted) setError(error instanceof Error ? error.message : "This account request failed. Please try again."); }
    finally { if (!controller.signal.aborted) setWorking(false); }
  };

  if (state.status === "ready" && activeSession(state.session) && (entry === "sign-in" || state.session.mode === "local")) {
    if (pathname !== "/" && isPublicPath(pathname)) return <PublicSite key={state.generation} pathname={pathname} signedIn adFree={state.session.mode === "local" || state.session.access.effective_tier === "studio" || state.session.access.capabilities.ad_free} />;
    return <AccountApp key={state.generation} session={state.session} onSignOut={() => { changeEntry("sign-in"); void signOut(); }} />;
  }
  const loading = state.status === "checking" || state.status === "signing-out";
  const alert = error || state.error;
  if (state.status === "ready" && state.session?.mode === "invited" && !state.session.authenticated && entry === "sign-in" && !alert && !notice && !accountOpened.current && isPublicPath(pathname) && !readSharedLink(pathname, window.location.search)) {
    return <PublicSite key={state.generation} pathname={pathname} />;
  }
  const recoveryAvailable = state.session?.mode === "invited" && state.session.recovery_available;
  const title = entry === "request" ? "Request access." : entry === "accept" ? "Set your password." : entry === "forgot" || entry === "reset" ? "Reset your password." : entry === "operator" ? "Operator recovery." : "A good story awaits.";
  const intro = entry === "request" ? "Leave your email to join Rill." : entry === "accept" ? "Accept your invitation with a public handle and password."
    : entry === "forgot" ? recoveryAvailable ? "Enter your sign-in email to request a recovery link." : "Ask your administrator for a recovery link, then enter its code to set a new password."
    : entry === "reset" ? "Sign in again after resetting your password."
    : entry === "operator" ? "Use a one-use code from your administrator."
    : "Rill is invitation-only.";
  return <div className="auth-shell">
    <header className="app-header auth-header"><a className="wordmark" href="/" aria-label="Rill home"><RillWordmark /></a><ThemeToggle /></header>
    <main className="auth-main" id="main">
      <section className="auth-panel" aria-labelledby="auth-heading">
        <div className="auth-symbol" aria-hidden="true"><RillMark size={48} /></div>
        {loading ? <><h1 id="auth-heading">{state.status === "signing-out" ? "Signing out" : "Opening your station"}</h1><p className="auth-progress" role="status"><Loader />{state.status === "signing-out" ? "Ending your account session" : "Checking your session"}</p></>
          : state.status === "error" ? <>
            <span className="section-kicker">Connection paused</span><h1 id="auth-heading">{state.retry === "logout" ? "Finish signing out" : "Let’s reconnect"}</h1>
            <p className="auth-error" role="alert"><WarningCircle />{state.error}</p>
            <Button onClick={() => { void (state.retry === "logout" ? signOut() : discoverSession(true)); }}>{state.retry === "logout" ? "Retry sign out" : "Retry connection"}</Button>
          </> : <>
            <span className="section-kicker">{entry === "operator" ? "Administrator-issued code" : "Your Rill account"}</span><h1 id="auth-heading">{title}</h1>
            <p className="auth-intro">{intro}</p>
            {entry === "request" ? <RequestAccess /> : <form className="auth-form" onSubmit={event => { void submit(event); }}>
              {(entry === "sign-in" || entry === "forgot" && recoveryAvailable) && <><label htmlFor="auth-email">Email</label><Input id="auth-email" name="email" type="email" autoComplete="username" autoCapitalize="none" spellCheck={false} maxLength={254} required value={email} onChange={event => { setEmail(event.target.value); setError(""); }} placeholder="you@example.com" disabled={working} /></>}
              {(entry === "accept" || entry === "reset" || entry === "operator") && <><label htmlFor="auth-token">{entry === "accept" ? "Invitation code" : entry === "reset" ? "Recovery code" : "Operator code"}</label><Input id="auth-token" name="account-code" type="password" autoComplete="off" autoCapitalize="none" spellCheck={false} maxLength={512} required value={token} onChange={event => { setToken(event.target.value); setError(""); }} placeholder={`Paste your ${entry === "accept" ? "invitation" : entry === "reset" ? "recovery" : "operator"} code`} disabled={working} /></>}
              {entry === "accept" && <><label htmlFor="auth-handle">Public handle</label><Input id="auth-handle" name="handle" autoComplete="nickname" autoCapitalize="none" spellCheck={false} minLength={1} maxLength={60} required value={handle} onChange={event => setHandle(event.target.value)} disabled={working} aria-describedby="auth-handle-help" /><p className="auth-field-help" id="auth-handle-help">English letters, numbers, underscores or hyphens; shown with your published stories.</p></>}
              {(entry === "sign-in" || entry === "accept" || entry === "reset") && <><label htmlFor="auth-password">{entry === "sign-in" ? "Password" : "New password"}</label><Input id="auth-password" name="password" type="password" autoComplete={entry === "sign-in" ? "current-password" : "new-password"} required maxLength={256} value={password} onChange={event => { setPassword(event.target.value); setError(""); }} disabled={working} aria-describedby={entry === "sign-in" ? undefined : "auth-password-help"} />{entry !== "sign-in" && <><p className="auth-field-help" id="auth-password-help">Use 15–128 characters.</p><label htmlFor="auth-confirm">Confirm password</label><Input id="auth-confirm" name="password-confirmation" type="password" autoComplete="new-password" required maxLength={256} value={confirmation} onChange={event => { setConfirmation(event.target.value); setError(""); }} disabled={working} /></>}</>}
              {alert && <p className="auth-error" id="auth-error" role="alert"><WarningCircle />{alert}</p>}
              {notice && <p className="auth-success" role="status"><Check />{notice}</p>}
              {(entry !== "forgot" || recoveryAvailable) && <Button type="submit" disabled={working}>{working && <Loader />}{working ? "Please wait…" : entry === "accept" ? "Set your password" : entry === "forgot" ? "Send recovery link" : entry === "reset" ? "Reset password" : "Sign in"}</Button>}
              {entry === "operator" && <p className="auth-help">Operator codes work once and expire. Ask your administrator for another if needed.</p>}
              {entry === "accept" && <p className="auth-help">Complimentary access needs no payment card.</p>}
            </form>}
            <div className="auth-links">
              {entry === "sign-in" ? <><button className="auth-secondary-link" onClick={() => changeEntry("request")}>Request access</button><button onClick={() => changeEntry("accept")}>Set your password with an invitation</button><button onClick={() => changeEntry("forgot")}>Reset password</button><button className="auth-secondary-link" onClick={() => changeEntry("operator")}>Use an operator code</button></> : <>
                {entry === "forgot" && <button onClick={() => changeEntry("reset")}>I have a recovery code</button>}
                <button onClick={() => changeEntry("sign-in")}><ArrowLeft />Back to sign in</button>
              </>}
            </div>
          </>}
      </section>
    </main>
  </div>;
}
