import { useRef } from "react";
import { ChartLine, Flag, SignOut, SlidersHorizontal, UserCircle, Wrench } from "@phosphor-icons/react";
import { DropdownMenu as Menu } from "radix-ui";
import { Link, useLocation } from "react-router";
import { Button } from "@/components/ui/button";
import type { ActiveSession } from "@/lib/session";
import { accessDate, planName } from "@/lib/access";
import { ThemeChoices } from "@/components/theme-toggle";
import { useReporter } from "@/components/listener-reporter";
import "./accounts.css";

export function AccountMenu({ session, canAdmin, onSignOut }: { session: ActiveSession; canAdmin: boolean; onSignOut: () => void }) {
  const reporter = useReporter();
  const trigger = useRef<HTMLButtonElement | null>(null);
  const { pathname } = useLocation();
  const inAdmin = pathname === "/admin" || pathname.startsWith("/admin/");
  const invited = session.mode === "invited";
  const handle = invited ? session.principal.handle : "Local listener";
  const access = invited ? session.access : undefined;
  return <Menu.Root>
    <Menu.Trigger asChild><Button ref={trigger} className="account-toggle" variant="ghost" aria-label={`Account: ${handle}`} title={handle}><UserCircle /><span>{handle}</span></Button></Menu.Trigger>
    <Menu.Portal><Menu.Content className="theme-menu account-menu" sideOffset={8} align="end">
      <Menu.Label className="account-menu-label"><span>{invited ? "Signed in as" : "Trusted local access"}</span><strong>{handle}</strong></Menu.Label>
      {access && <Menu.Label className="account-access-summary"><strong>{planName(access.effective_tier)} plan</strong>{access.grant_active && access.grant ? <p>{planName(access.grant.tier)} complimentary access ends {accessDate(access.grant.expires_at)}.<br />After expiry: {planName(access.base_tier)}. Your saved work remains available.</p> : null}</Menu.Label>}
      <Menu.Item asChild className="theme-menu-item"><Link to="/you" viewTransition><ChartLine /><span>Your listening</span></Link></Menu.Item>
      <Menu.Item asChild className="theme-menu-item"><Link to="/you/preferences" viewTransition><SlidersHorizontal /><span>Preferences</span></Link></Menu.Item>
      {canAdmin && <Menu.Item asChild className="theme-menu-item"><Link to="/admin" viewTransition={!inAdmin}><Wrench /><span>Admin</span></Link></Menu.Item>}
      <Menu.Item className="theme-menu-item" onSelect={() => reporter?.open(undefined, trigger.current)}><Flag /><span>Report a problem or idea</span></Menu.Item>
      <Menu.Separator className="menu-separator" />
      <ThemeChoices />
      {invited && <>
        <Menu.Separator className="menu-separator" />
        <Menu.Item asChild><button className="theme-menu-item account-menu-item" onClick={onSignOut}><SignOut /><span>Sign out</span></button></Menu.Item>
      </>}
    </Menu.Content></Menu.Portal>
  </Menu.Root>;
}
