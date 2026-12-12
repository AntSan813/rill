"use client";

import { useEffect, useState } from "react";
import { ArrowRight, ArrowUpRight } from "@phosphor-icons/react";
import { RillWordmark } from "@/components/brand";
import { PublicCreate } from "@/components/public-create";
import { PublicLanding } from "@/components/public-landing";
import { StationDirectory, StationListening } from "@/components/public-listen";
import { ThemeToggle } from "@/components/theme-toggle";
import { Button } from "@/components/ui/button";
import { eligibleGoogleAds, type ListenerAdPolicy } from "@/lib/advertising-api";
import { publicAbout, publicContact, publicPrivacy, publicPrivacyLinks } from "@/lib/public-content";
import { publicRead } from "@/lib/public-listening";
import "@/components/public-site.css";

/** The advertising policy for this visitor, re-read like signed-in listening so operator changes reach long sessions. */
function usePublicAdPolicy(adFree: boolean) {
  const [policy, setPolicy] = useState<ListenerAdPolicy | null>(null);
  useEffect(() => {
    if (adFree) { setPolicy(null); return; }
    const controller = new AbortController();
    const read = () => void publicRead<ListenerAdPolicy>("/v1/public/ad-policy", controller.signal).then(value => {
      if (!controller.signal.aborted) setPolicy(value);
    }).catch(() => {});
    read(); const timer = window.setInterval(read, 60_000);
    return () => { clearInterval(timer); controller.abort(); };
  }, [adFree]);
  return policy;
}
function displayPlacement(policy: ListenerAdPolicy | null) {
  const google = eligibleGoogleAds(policy);
  return google?.display_enabled && /^ca-pub-\d{16}$/.test(google.display_client) && /^\d{1,20}$/.test(google.display_slot) ? google : null;
}

function PublicInformation({ privacy }: { privacy: boolean }) {
  const sections = privacy ? publicPrivacy : publicAbout;
  const contact = publicContact();
  return <article className="public-information"><h1 id="public-heading">{privacy ? "Privacy at Rill" : "Meet Rill."}</h1>{sections.map(section => <section key={section.title}><h2>{section.title}</h2><p>{section.text}</p></section>)}{privacy && <section><h2>Advertising information and choices</h2><ul className="public-privacy-links">{publicPrivacyLinks.map(link => <li key={link.url}><a href={link.url} target="_blank" rel="noopener noreferrer">{link.title}<ArrowUpRight size={15} /><span className="sr-only"> (opens in a new tab)</span></a></li>)}</ul></section>}{contact && <section><h2>{privacy ? "Privacy questions" : "Contact"}</h2><p>Contact <a href={`mailto:${contact}`}>{contact}</a>{privacy ? " with questions about privacy at Rill." : " with questions about Rill."}</p></section>}{!privacy && <Button asChild size="lg"><a href="/listen">Find a station<ArrowRight /></a></Button>}</article>;
}

export function isPublicPath(path: string) { return path === "/" || path === "/listen" || path.startsWith("/listen/") || path === "/about" || path === "/create" || path === "/privacy"; }
export function PublicSite({ pathname, signedIn = false, adFree = false }: { pathname: string; signedIn?: boolean; adFree?: boolean }) {
  const adPolicy = usePublicAdPolicy(adFree), adConfig = displayPlacement(adPolicy);
  const parts = pathname.split("/").filter(Boolean);
  let stationID = "", segmentID = "";
  try { stationID = decodeURIComponent(parts[1] || ""); segmentID = decodeURIComponent(parts[2] || ""); } catch { /* Invalid routes keep the unavailable-station state. */ }
  const landing = parts.length === 0;
  useEffect(() => {
    document.title = pathname === "/privacy" ? "Privacy · Rill" : pathname === "/about" ? "About · Rill" : pathname === "/create" ? "Create · Rill" : pathname.startsWith("/listen") ? "Listen · Rill" : "Rill · Your world, in conversation";
  }, [pathname]);
  const contact = publicContact();
  return <div className="public-site"><a className="skip-link" href="#main">Skip to content</a><header className="public-header"><a className="wordmark" href="/" aria-label="Rill home"><RillWordmark /></a><nav aria-label="Public navigation"><a href="/listen" aria-current={parts[0] === "listen" ? "page" : undefined}>Listen</a><a href="/create" aria-current={parts[0] === "create" ? "page" : undefined}>Create</a><a href="/about" aria-current={parts[0] === "about" ? "page" : undefined}>About</a></nav><div className="public-header-actions"><ThemeToggle /><Button variant="outline" asChild><a href={signedIn ? "/" : "/sign-in"}>{signedIn ? <><span className="public-header-long">Open your station</span><span className="public-header-short">Your station</span></> : "Sign in"}</a></Button></div></header><div className="public-scroll"><main id="main" data-page={landing ? "landing" : parts[0] === "create" ? "create" : undefined}>{parts[0] === "create" ? <PublicCreate /> : parts[0] === "about" || parts[0] === "privacy" ? <PublicInformation privacy={parts[0] === "privacy"} /> : parts[0] === "listen" ? stationID ? <StationListening key={stationID} stationID={stationID} segmentID={segmentID || undefined} adPolicy={adPolicy} adConfig={adConfig} /> : <StationDirectory adPolicy={adPolicy} /> : <PublicLanding adPolicy={adPolicy} display={adConfig} />}</main><footer className="public-footer"><span>Rill. Your world, in conversation.</span><div><a href="/create">Create</a><a href="/about">About</a><a href="/privacy">Privacy</a>{contact && <a href={`mailto:${contact}`}>Contact</a>}</div></footer></div></div>;
}
