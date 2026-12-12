import { ReportProblemButton } from "@/components/listener-reporter";
import { useEffect, useRef, useState, type FormEvent } from "react";
import { Check, Copy, EnvelopeSimple, MagnifyingGlass, Plus, UsersThree, WarningCircle, X } from "@phosphor-icons/react";
import { Loader } from "@/components/loader";
import { Button } from "@/components/ui/button";
import { SuccessIcon } from "@/components/success-icon";
import { Input } from "@/components/ui/input";
import { Badge } from "@/components/ui/badge";
import { accountsAPI, type AccessRequest, type AccountAction, type AdminAccount, type Delivery, type Invitation, type InviteAssignment } from "@/lib/accounts-api";
import { accessDate, planName, type PlanTier } from "@/lib/access";
import { ApiError } from "@/lib/http";
import { accountAuthority } from "@/lib/session";
import "./accounts.css";
import { PageHeader } from "@/components/page-header";

const message = (error: unknown) => error instanceof Error ? error.message : "This account request could not be completed.";
const defaultAssignment = (): InviteAssignment => ({ tier: "studio", duration_days: 30, expires_in_hours: 168, delivery: "copy" });
const validAssignment = (value: InviteAssignment) => Number.isInteger(value.duration_days) && value.duration_days >= 1 && value.duration_days <= 365 && Number.isInteger(value.expires_in_hours) && value.expires_in_hours >= 1 && value.expires_in_hours <= 720;
const titleCase = (value: string) => value[0].toUpperCase() + value.slice(1);
type Secret = { label: string; url: string; expires: string };
type MutationNotice = { notice: string; failed: boolean };
type Mutation = (operation: (signal: AbortSignal) => Promise<void | MutationNotice>, success: string) => Promise<void>;
const deliveryFailure = (kind: "invitation" | "recovery", status: string): MutationNotice | undefined => status === "failed" ? { notice: kind === "invitation" ? "Invitation saved, but email delivery failed. Reissue it for copy to deliver a new link manually, or retry email delivery." : "Recovery link created, but email delivery failed. Create a recovery link for copy to deliver it manually, or retry email delivery.", failed: true } : undefined;

export function AdminAccounts() {
  const [accounts, setAccounts] = useState<AdminAccount[]>([]), [invitations, setInvitations] = useState<Invitation[]>([]);
  const [query, setQuery] = useState(""), [search, setSearch] = useState(""), [selected, setSelected] = useState<string | null>(null), [creating, setCreating] = useState(false);
  const [loading, setLoading] = useState(true), [busy, setBusy] = useState(false), [error, setError] = useState(""), [notice, setNotice] = useState(""), [epoch, setEpoch] = useState(0), [secret, setSecret] = useState<Secret | null>(null), [noticeFailure, setNoticeFailure] = useState(false);
  const pending = useRef<AbortController | null>(null);
  const session = accountAuthority().session;
  const emailDelivery = session.mode === "invited" && session.recovery_available === true;
  useEffect(() => {
    const controller = new AbortController(); setLoading(true); setError("");
    void Promise.all([accountsAPI.accounts(search, controller.signal), accountsAPI.invitations(controller.signal)]).then(([next, invite]) => {
      if (!controller.signal.aborted) { setAccounts(next.accounts || []); setInvitations(invite.invitations || []); }
    }).catch(error => { if (!controller.signal.aborted) setError(message(error)); }).finally(() => { if (!controller.signal.aborted) setLoading(false); });
    return () => controller.abort();
  }, [search, epoch]);
  useEffect(() => () => pending.current?.abort(), []);
  const mutate: Mutation = async (operation, success) => {
    if (busy) return;
    const controller = new AbortController(); pending.current = controller;
    setBusy(true); setError(""); setNotice(""); setNoticeFailure(false); setSecret(null);
    try {
      const result = await operation(controller.signal);
      if (!controller.signal.aborted) { setNotice(result?.notice || success); setNoticeFailure(result?.failed || false); setEpoch(value => value + 1); }
    } catch (error) { if (!controller.signal.aborted) { if (error instanceof ApiError && error.status === 409) { setNotice(message(error)); setNoticeFailure(true); setEpoch(value => value + 1); } else setError(message(error)); } }
    finally { if (!controller.signal.aborted) setBusy(false); }
  };
  const account = accounts.find(value => value.account_id === selected);
  const choose = (id: string | null) => { if (!busy) { setSelected(id); setCreating(false); setSecret(null); setNotice(""); setError(""); } };
  const create = (email: string, assignment: InviteAssignment) => mutate(async signal => {
    const result = await accountsAPI.invite(email, assignment, signal);
    if (signal.aborted) return;
    setCreating(false); setSearch(""); setQuery(""); setSelected(result.account.account_id);
    if (result.acceptance_url) setSecret({ label: "Invitation link", url: result.acceptance_url, expires: result.invitation.expires_at });
    return deliveryFailure("invitation", result.delivery_status);
  }, assignment.delivery === "email" ? "Invitation issued for email delivery." : "Pending account prepared. Copy the invitation link to deliver it.");
  return <section className="accounts-page" aria-labelledby="accounts-heading">
    <PageHeader title="Accounts" titleId="accounts-heading" actions={<Button disabled={busy} onClick={() => { choose(null); setCreating(true); }}><Plus />Invite by email</Button>} />
    <form className="accounts-search" onSubmit={event => { event.preventDefault(); choose(null); setSearch(query.trim()); }}><div><MagnifyingGlass /><Input aria-label="Search accounts" placeholder="Search email or public handle" value={query} onChange={event => setQuery(event.target.value)} disabled={busy} /></div><Button variant="outline" disabled={busy} type="submit">Find accounts</Button></form>
    {error && <p className="accounts-alert" role="alert"><WarningCircle />{error}<Button variant="ghost" disabled={busy} onClick={() => setEpoch(value => value + 1)}>Reload accounts</Button><ReportProblemButton fromError /></p>}
    {notice && <p className={noticeFailure ? "accounts-alert" : "accounts-notice"} role={noticeFailure ? "alert" : "status"}>{noticeFailure ? <WarningCircle /> : <Check />}{notice}</p>}
    {secret && <SecretLink value={secret} onClose={() => setSecret(null)} />}
    <AccessRequests epoch={epoch} busy={busy} mutate={mutate} onSecret={setSecret} />
    <div className="accounts-layout">
      <section className="accounts-list" aria-label="Accounts"><div className="accounts-section-title"><UsersThree /><h2>Accounts</h2><span>{accounts.length}</span></div>
        {loading ? <p className="accounts-help" role="status"><Loader />Loading accounts…</p> : !accounts.length ? <p className="accounts-help">{search ? "No accounts match this search." : "Invite someone by email to prepare their account."}</p> : accounts.map(value => <button key={value.account_id} className="accounts-row" aria-label={`Manage ${value.email || value.handle}`} aria-pressed={value.account_id === selected} disabled={busy} onClick={() => choose(value.account_id)}><span><strong>{value.email || value.handle}</strong><small>{value.handle || "Handle chosen at acceptance"}</small></span><span><Badge variant="outline">{titleCase(value.status)}</Badge><small>{planName(value.access.effective_tier)}</small></span></button>)}
      </section>
      <div className="accounts-detail">
        {creating ? <section className="accounts-card"><h2>Invite by email</h2><InvitationForm busy={busy} emailDelivery={emailDelivery} onSave={create} onCancel={() => setCreating(false)} /></section>
          : account ? <AccountDetails key={`${account.account_id}-${account.revision}-${account.grant?.revision || 0}`} account={account} invitations={invitations.filter(value => value.account_id === account.account_id)} busy={busy} emailDelivery={emailDelivery} mutate={mutate} onSecret={setSecret} />
            : <section className="accounts-card accounts-empty"><UsersThree /><h2>Choose an account</h2><p className="accounts-help">Inspect its access, invitation and administrative history, or prepare a new invitation.</p></section>}
      </div>
    </div>
  </section>;
}

function AccessRequests({ epoch, busy, mutate, onSecret }: { epoch: number; busy: boolean; mutate: Mutation; onSecret: (value: Secret) => void }) {
  const [requests, setRequests] = useState<AccessRequest[]>([]), [total, setTotal] = useState(0), [loading, setLoading] = useState(true), [error, setError] = useState("");
  const [reload, setReload] = useState(0);
  useEffect(() => {
    const controller = new AbortController(); setLoading(true); setError("");
    void accountsAPI.accessRequests(controller.signal).then(value => {
      if (!controller.signal.aborted) { setRequests(value.requests.filter(request => request.status === "pending")); setTotal(value.total); }
    }).catch(error => { if (!controller.signal.aborted) setError(message(error)); }).finally(() => { if (!controller.signal.aborted) setLoading(false); });
    return () => controller.abort();
  }, [epoch, reload]);
  const invite = (request: AccessRequest) => mutate(async signal => {
    const result = await accountsAPI.inviteRequest(request.id, signal);
    if (signal.aborted) return;
    if (result.acceptance_url) onSecret({ label: "Invitation link", url: result.acceptance_url, expires: result.invitation.expires_at });
    return deliveryFailure("invitation", result.delivery_status) ?? { notice: result.acceptance_url ? "Invitation issued. Copy the link to deliver it." : "Invitation issued for email delivery.", failed: false };
  }, "Invitation issued.");
  return <section className="accounts-card access-requests" aria-labelledby="access-requests-heading">
    <div className="accounts-card-heading"><h2 id="access-requests-heading">Access requests</h2><Badge variant="secondary" aria-label={`${total} pending access requests`}>{total} pending</Badge></div>
    {!loading && !error && total > 100 && <p className="accounts-help">Showing the newest 100</p>}
    {loading ? <p className="accounts-help" role="status"><Loader />Loading access requests…</p>
      : error ? <p className="accounts-alert" role="alert">{error}<Button variant="ghost" disabled={busy} onClick={() => setReload(value => value + 1)}>Reload requests</Button><ReportProblemButton fromError /></p>
        : !requests.length ? <p className="accounts-help">No pending requests.</p>
          : <ul className="access-request-list">{requests.map(request => <li key={request.id} aria-label={`Access request from ${request.email}`}><div><strong>{request.email}</strong><dl><div><dt>First request</dt><dd><time dateTime={request.first_requested_at}>{accessDate(request.first_requested_at)}</time></dd></div><div><dt>Last request</dt><dd><time dateTime={request.last_requested_at}>{accessDate(request.last_requested_at)}</time></dd></div></dl></div><div className="accounts-actions"><Button disabled={busy} onClick={() => void invite(request)}>Invite</Button><Button variant="ghost" disabled={busy} onClick={() => void mutate(async signal => { await accountsAPI.dismissRequest(request.id, signal); }, "Access request dismissed.")}>Dismiss</Button></div></li>)}</ul>}
  </section>;
}

function AssignmentFields({ value, onChange, disabled, prefix }: { value: InviteAssignment; onChange: (value: InviteAssignment) => void; disabled: boolean; prefix: string }) {
  return <div className="accounts-form-grid"><label htmlFor={`${prefix}-tier`}>Assigned plan<select id={`${prefix}-tier`} aria-label="Assigned plan" value={value.tier} disabled={disabled} onChange={event => onChange({ ...value, tier: event.target.value as PlanTier })}><option value="studio">Studio</option><option value="creator">Creator</option><option value="free">Free</option></select></label><label htmlFor={`${prefix}-duration`}>Complimentary days<Input id={`${prefix}-duration`} type="number" required min={1} max={365} step={1} value={value.duration_days || ""} disabled={disabled} onChange={event => onChange({ ...value, duration_days: Number(event.target.value) })} /></label><label htmlFor={`${prefix}-deadline`}>Accept within (hours)<Input id={`${prefix}-deadline`} type="number" required min={1} max={720} step={1} value={value.expires_in_hours || ""} disabled={disabled} onChange={event => onChange({ ...value, expires_in_hours: Number(event.target.value) })} /></label></div>;
}

function InvitationForm({ busy, emailDelivery, onSave, onCancel }: { busy: boolean; emailDelivery: boolean; onSave: (email: string, assignment: InviteAssignment) => Promise<void>; onCancel: () => void }) {
  const [email, setEmail] = useState(""), [assignment, setAssignment] = useState(defaultAssignment);
  const submit = (event: FormEvent) => { event.preventDefault(); void onSave(email, assignment); };
  return <form className="accounts-form" onSubmit={submit}><label htmlFor="invitation-email">Recipient email<Input id="invitation-email" type="email" required autoComplete="off" autoCapitalize="none" maxLength={254} value={email} disabled={busy} onChange={event => setEmail(event.target.value)} placeholder="listener@example.com" /></label><AssignmentFields value={assignment} onChange={setAssignment} disabled={busy} prefix="invitation" /><p className="accounts-help">The deadline is for acceptance; plan days start when the invitation is accepted.</p><DeliveryChoice value={assignment.delivery} onChange={delivery => setAssignment({ ...assignment, delivery })} disabled={busy} emailDelivery={emailDelivery} /><div className="accounts-actions"><Button type="button" variant="ghost" disabled={busy} onClick={onCancel}>Cancel</Button><Button disabled={busy || !email.trim() || !validAssignment(assignment)}>{busy && <Loader />}{assignment.delivery === "email" ? "Create and email invitation" : "Create invitation for copy"}</Button></div></form>;
}

function DeliveryChoice({ value, onChange, disabled, emailDelivery }: { value: Delivery; onChange: (value: Delivery) => void; disabled: boolean; emailDelivery: boolean }) {
  return <label className="accounts-delivery">Deliver by<select aria-label="Deliver by" value={value} disabled={disabled} onChange={event => onChange(event.target.value as Delivery)}><option value="copy">Copy a link manually</option>{emailDelivery && <option value="email">Send an email</option>}</select>{!emailDelivery && <small>Email delivery is unavailable. Copy a link instead.</small>}</label>;
}

function AccountDetails({ account, invitations, busy, emailDelivery, mutate, onSecret }: { account: AdminAccount; invitations: Invitation[]; busy: boolean; emailDelivery: boolean; mutate: Mutation; onSecret: (value: Secret) => void }) {
  const [tier, setTier] = useState<PlanTier>(account.grant?.tier || "studio"), [duration, setDuration] = useState(30), [delivery, setDelivery] = useState<Delivery>("copy");
  const [actions, setActions] = useState<AccountAction[]>([]), [actionError, setActionError] = useState("");
  useEffect(() => {
    const controller = new AbortController();
    void accountsAPI.actions(account.account_id, controller.signal).then(value => { if (!controller.signal.aborted) setActions(value.actions || []); }).catch(error => { if (!controller.signal.aborted) setActionError(message(error)); });
    return () => controller.abort();
  }, [account.account_id]);
  const { access } = account;
  const changeGrant = (action: "assign" | "extend" | "revoke") => mutate(async signal => {
    if (action === "assign") await accountsAPI.grant(account, tier, duration, signal);
    else await accountsAPI.changeGrant(account, action, action === "extend" ? duration : undefined, signal);
  }, action === "revoke" ? "Complimentary access revoked. The account and saved work remain intact." : "Complimentary access saved.");
  const recovery = () => mutate(async signal => {
    const result = await accountsAPI.recovery(account, delivery, signal);
    if (!signal.aborted && result.reset_url) onSecret({ label: "Password recovery link", url: result.reset_url, expires: result.expires_at });
    return deliveryFailure("recovery", result.delivery_status);
  }, delivery === "email" ? "Recovery delivery requested." : "Recovery link created for deliberate delivery.");
  return <>
    <section className="accounts-card"><div className="accounts-card-heading"><h2>{account.email || account.handle}</h2><Badge variant="secondary">{titleCase(account.status)}</Badge></div><dl className="accounts-facts"><div><dt>Public handle</dt><dd>{account.handle || "Chosen at acceptance"}</dd></div><div><dt>Account role</dt><dd>{titleCase(account.role)}</dd></div><div><dt>Effective plan</dt><dd>{planName(access.effective_tier)}</dd></div><div><dt>Base plan after expiry</dt><dd>{planName(access.base_tier)}</dd></div><div><dt>Complimentary access</dt><dd>{access.grant ? `${planName(access.grant.tier)} · ${access.grant_active ? "Active" : access.grant.revoked_at ? "Revoked" : "Expired"}` : "None"}</dd></div>{access.grant && <div><dt>Plan expiry</dt><dd><time dateTime={access.grant.expires_at}>{accessDate(access.grant.expires_at)}</time></dd></div>}</dl><div className="accounts-actions">{account.status === "suspended" ? <Button variant="outline" disabled={busy} onClick={() => void mutate(async signal => { const restored = await accountsAPI.accountAction(account, "resume", signal); if (restored.status === "pending") return { notice: "Account restored to pending. Reissue its invitation to complete activation.", failed: false }; }, "Account resumed. The user can sign in again.")}>Resume account</Button> : <Button variant="outline" disabled={busy} onClick={() => void mutate(async signal => { await accountsAPI.accountAction(account, "suspend", signal); }, "Account suspended. Its sessions and access codes were revoked; saved work is preserved.")}>Suspend account</Button>}<Button variant="outline" disabled={busy || account.status !== "active"} onClick={() => void mutate(async signal => { await accountsAPI.accountAction(account, "sessions/revoke", signal); }, "Existing sessions and operator codes revoked.")}>Revoke sessions</Button></div></section>
    {account.status === "suspended" && !account.activated_at && <p className="accounts-help">This account has not accepted an invitation. Resume it, then reissue the invitation to choose its plan and activate access.</p>}
    {!!invitations.length && <section className="accounts-card"><h2>Invitations</h2>{invitations.map(invitation => <InvitationDetails key={`${invitation.id}-${invitation.revision}`} invitation={invitation} busy={busy} emailDelivery={emailDelivery} mutate={mutate} onSecret={onSecret} />)}</section>}
    {account.activated_at && <section className="accounts-card"><h2>Complimentary plan</h2><p className="accounts-help">Grant changes preserve the account's saved work and role.</p><div className="accounts-form-grid"><label htmlFor="grant-tier">Grant plan<select id="grant-tier" aria-label="Grant plan" value={tier} disabled={busy} onChange={event => setTier(event.target.value as PlanTier)}><option value="studio">Studio</option><option value="creator">Creator</option><option value="free">Free</option></select></label><label htmlFor="grant-duration">Grant days<Input id="grant-duration" type="number" min={1} max={365} step={1} value={duration || ""} disabled={busy} onChange={event => setDuration(Number(event.target.value))} /></label></div><div className="accounts-actions"><Button disabled={busy || !Number.isInteger(duration) || duration < 1 || duration > 365} onClick={() => void changeGrant("assign")}>{account.grant ? "Replace grant" : "Assign grant"}</Button>{account.grant && <><Button variant="outline" disabled={busy || !!account.grant.revoked_at || !Number.isInteger(duration) || duration < 1 || duration > 365} onClick={() => void changeGrant("extend")}>Extend grant</Button><Button variant="outline" disabled={busy || !!account.grant.revoked_at} onClick={() => void changeGrant("revoke")}>Revoke grant</Button></>}</div><p className="accounts-help">After expiry: {planName(access.base_tier)}. An extension adds days from the current expiry or today, whichever is later.</p></section>}
    {account.status === "active" && account.email && <section className="accounts-card"><h2>Password recovery</h2><p className="accounts-help">The recipient chooses their password.</p><DeliveryChoice value={delivery} onChange={setDelivery} disabled={busy} emailDelivery={emailDelivery} /><Button variant="outline" disabled={busy} onClick={() => void recovery()}><EnvelopeSimple />{delivery === "email" ? "Email recovery link" : "Create recovery link for copy"}</Button></section>}
    <section className="accounts-card"><h2>Administrative history</h2>{actionError ? <p className="accounts-help" role="alert">{actionError}<ReportProblemButton fromError /></p> : !actions.length ? <p className="accounts-help">No recorded actions.</p> : <ul className="account-action-list">{actions.map(action => <li key={action.id}><strong>{action.action.replaceAll("_", " ")}</strong><span>{action.result} · {accessDate(action.at)}</span></li>)}</ul>}</section>
  </>;
}

function InvitationDetails({ invitation, busy, emailDelivery, mutate, onSecret }: { invitation: Invitation; busy: boolean; emailDelivery: boolean; mutate: Mutation; onSecret: (value: Secret) => void }) {
  const [assignment, setAssignment] = useState<InviteAssignment>({ tier: invitation.tier, duration_days: invitation.duration_days, expires_in_hours: 168, delivery: "copy" });
  const reissue = () => mutate(async signal => {
    const result = await accountsAPI.reissue(invitation, assignment, signal);
    if (!signal.aborted && result.acceptance_url) onSecret({ label: "Invitation link", url: result.acceptance_url, expires: result.invitation.expires_at });
    return deliveryFailure("invitation", result.delivery_status);
  }, assignment.delivery === "email" ? "Invitation reissued for email delivery. Previous codes no longer work." : "Invitation reissued. Copy the new link; previous codes no longer work.");
  return <article className="account-invitation"><div className="accounts-card-heading"><strong>{planName(invitation.tier)} · {invitation.duration_days} complimentary days</strong><Badge variant="outline">{titleCase(invitation.status)}</Badge></div><p className="accounts-help">{invitation.accepted_at ? `Accepted ${accessDate(invitation.accepted_at)}` : `Acceptance deadline: ${accessDate(invitation.expires_at)}`}</p>{invitation.status !== "accepted" && <><AssignmentFields value={assignment} onChange={setAssignment} disabled={busy} prefix={`reissue-${invitation.id}`} /><DeliveryChoice value={assignment.delivery} onChange={delivery => setAssignment({ ...assignment, delivery })} disabled={busy} emailDelivery={emailDelivery} /><div className="accounts-actions"><Button variant="outline" disabled={busy || !validAssignment(assignment)} onClick={() => void reissue()}>{assignment.delivery === "email" ? "Reissue and email invitation" : "Reissue invitation for copy"}</Button><Button variant="outline" disabled={busy || invitation.status === "revoked"} onClick={() => void mutate(async signal => { await accountsAPI.revokeInvitation(invitation, signal); }, "Invitation revoked. Its pending account remains available for reissue.")}>Revoke invitation</Button></div></>}</article>;
}

function SecretLink({ value, onClose }: { value: Secret; onClose: () => void }) {
  const [revealed, setRevealed] = useState(false), [copied, setCopied] = useState(0), [error, setError] = useState("");
  let valid = false;
  try { const url = new URL(value.url, window.location.origin); valid = url.origin === window.location.origin && (url.hash.startsWith("#invite=") || url.hash.startsWith("#reset=")); } catch { /* Invalid links stay behind a readable failure state. */ }
  const copy = async () => { setError(""); try { await navigator.clipboard.writeText(value.url); setCopied(value => value + 1); } catch { setRevealed(true); setError("Select and copy the link below."); } };
  if (!valid) return <p className="accounts-alert" role="alert">This account link has an invalid address.<Button variant="ghost" onClick={onClose}>Dismiss</Button><ReportProblemButton fromError /></p>;
  return <section className="account-secret" aria-label={value.label}><div className="accounts-card-heading"><h2>{value.label}</h2><Button variant="ghost" size="icon" aria-label="Dismiss account link" onClick={onClose}><X /></Button></div><p className="accounts-help">One use · Expires {accessDate(value.expires)}.</p><div className="account-secret-controls"><Input aria-label={value.label} readOnly autoComplete="off" type={revealed ? "text" : "password"} value={value.url} /><Button variant="outline" onClick={() => void copy()}><SuccessIcon success={copied}><Copy /></SuccessIcon>{copied ? "Copied" : "Copy link"}</Button><Button variant="ghost" onClick={() => setRevealed(value => !value)}>{revealed ? "Hide link" : "Show link"}</Button></div>{error && <p className="accounts-help" role="status">{error}</p>}</section>;
}
