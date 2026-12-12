import { request } from "@/lib/http";
import type { AccountAccess, AccessGrant, PlanTier } from "@/lib/access";

export type AccessRequest = { id: string; email: string; status: "pending" | "invited" | "dismissed"; first_requested_at: string; last_requested_at: string; receipt_sent_at?: string; decided_at?: string; decided_by?: string; invitation_id?: string };
export type AdminGrant = AccessGrant & { account_id: string; revision: number };
export type AdminAccount = {
  account_id: string;
  listener_id: string;
  role: "listener" | "admin";
  handle: string;
  email?: string;
  created_at: string;
  activated_at?: string;
  active: boolean;
  status: "pending" | "active" | "suspended";
  revision: number;
  base_tier: PlanTier;
  access: AccountAccess;
  grant?: AdminGrant;
};
export type Invitation = {
  id: string;
  account_id: string;
  email: string;
  tier: PlanTier;
  duration_days: number;
  created_at: string;
  expires_at: string;
  revision: number;
  status: "pending" | "expired" | "accepted" | "revoked";
  accepted_at?: string;
  revoked_at?: string;
};
export type Delivery = "copy" | "email";
export type InviteAssignment = { tier: PlanTier; duration_days: number; expires_in_hours: number; delivery: Delivery };
export type InvitationResult = { account: AdminAccount; invitation: Invitation; delivery_status: string; acceptance_url?: string };
export type RecoveryResult = { account: AdminAccount; delivery_status: string; reset_url?: string; expires_at: string };
export type AccountAction = { id: number; actor_id: string; account_id: string; action: string; at: string; result: string; revision: number };
const post = <T>(path: string, body: object, signal?: AbortSignal) => request<T>(path, { method: "POST", body: JSON.stringify(body), signal });
const accountPath = (id: string) => `/v1/admin/accounts/${encodeURIComponent(id)}`;
const invitationPath = (id: string) => `/v1/admin/invitations/${encodeURIComponent(id)}`;
export const accountsAPI = {
  accessRequests: (signal?: AbortSignal) => request<{ requests: AccessRequest[]; total: number }>("/v1/admin/access-requests", { signal }),
  inviteRequest: (id: string, signal?: AbortSignal) => post<InvitationResult>(`/v1/admin/access-requests/${encodeURIComponent(id)}/invite`, {}, signal),
  dismissRequest: (id: string, signal?: AbortSignal) => post<AccessRequest>(`/v1/admin/access-requests/${encodeURIComponent(id)}/dismiss`, {}, signal),
  accounts: (query: string, signal?: AbortSignal) => request<{ accounts: AdminAccount[] }>(`/v1/admin/accounts?q=${encodeURIComponent(query)}`, { signal }),
  invitations: (signal?: AbortSignal) => request<{ invitations: Invitation[] }>("/v1/admin/invitations", { signal }),
  invite: (email: string, assignment: InviteAssignment, signal?: AbortSignal) => post<InvitationResult>("/v1/admin/invitations", { email: email.trim(), ...assignment }, signal),
  reissue: (invitation: Invitation, assignment: InviteAssignment, signal?: AbortSignal) => post<InvitationResult>(`${invitationPath(invitation.id)}/reissue`, { revision: invitation.revision, ...assignment }, signal),
  revokeInvitation: (invitation: Invitation, signal?: AbortSignal) => post<Invitation>(`${invitationPath(invitation.id)}/revoke`, { revision: invitation.revision }, signal),
  accountAction: (account: AdminAccount, action: "suspend" | "resume" | "sessions/revoke", signal?: AbortSignal) => post<AdminAccount>(`${accountPath(account.account_id)}/${action}`, { revision: account.revision }, signal),
  recovery: (account: AdminAccount, delivery: Delivery, signal?: AbortSignal) => post<RecoveryResult>(`${accountPath(account.account_id)}/password-reset`, { revision: account.revision, delivery }, signal),
  grant: (account: AdminAccount, tier: PlanTier, duration: number, signal?: AbortSignal) => request<{ grant: AdminGrant; access: AccountAccess }>(`${accountPath(account.account_id)}/grant`, { method: "PUT", body: JSON.stringify({ revision: account.grant?.revision || 0, tier, duration_days: duration }), signal }),
  changeGrant: (account: AdminAccount, action: "extend" | "revoke", duration?: number, signal?: AbortSignal) => post<{ grant: AdminGrant; access: AccountAccess }>(`${accountPath(account.account_id)}/grant/${action}`, { revision: account.grant?.revision || 0, ...(duration === undefined ? {} : { duration_days: duration }) }, signal),
  actions: (id: string, signal?: AbortSignal) => request<{ actions: AccountAction[] }>(`/v1/admin/account-actions?account_id=${encodeURIComponent(id)}`, { signal }),
};
