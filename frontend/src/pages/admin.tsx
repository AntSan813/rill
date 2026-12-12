import { lazy, Suspense, useEffect, useLayoutEffect, useRef, useState } from "react";
import { ReportProblemButton } from "@/components/listener-reporter";
import { Link, NavLink, Outlet, useLocation, useParams, useSearchParams } from "react-router";
import { ArrowRight, ChartBar, CurrencyCircleDollar, Flag, Gauge, Megaphone, Rss, Sparkle, TreeStructure, UsersThree, Wallet, Wrench } from "@phosphor-icons/react";
import { betaFeatures } from "@/lib/beta-features";
import { api, type NewsStatus } from "@/lib/api";
import { feedbackAPI, type ProductionStatus } from "@/lib/feedback-api";
import { hasDollarBudgets } from "@/lib/usage-limits";
import { formatMicroUSD } from "@/lib/usage-display";
import { studioPath } from "@/lib/share-links";
import { useShell } from "@/shell-context";
import { Loader } from "@/components/loader";
import { PageHeader } from "@/components/page-header";
import { useTabContentMotion } from "@/hooks/use-tab-motion";
import { useReducedMotion } from "@/lib/motion";
import "@/components/admin.css";
import "@/components/system-settings.css";

const AdminStudio = lazy(() => import("@/components/admin-studio").then(module => ({ default: module.AdminStudio })));
const AdminAccounts = lazy(() => import("@/components/admin-accounts").then(module => ({ default: module.AdminAccounts })));
const AdminInsights = lazy(() => import("@/components/admin-insights").then(module => ({ default: module.AdminInsights })));
const FeedbackAdmin = lazy(() => import("@/components/feedback-admin").then(module => ({ default: module.FeedbackAdmin })));
const ProductionControls = lazy(() => import("@/components/production-controls").then(module => ({ default: module.ProductionControls })));
const ProductionModelSettings = lazy(() => import("@/components/production-model-settings").then(module => ({ default: module.ProductionModelSettings })));
const UsageSettings = lazy(() => import("@/components/usage-settings").then(module => ({ default: module.UsageSettings })));
const AdvertisingSettings = lazy(() => import("@/components/advertising-settings").then(module => ({ default: module.AdvertisingSettings })));

const areas = [
  { to: "/admin", label: "Overview", icon: Gauge, end: true },
  { to: "/admin/production", label: "Production", icon: CurrencyCircleDollar, end: false },
  { to: "/admin/usage-limits", label: "Usage limits", icon: Wallet, end: false },
  { to: "/admin/ai", label: "AI", icon: Sparkle, end: false },
  { to: "/admin/sources", label: "Sources & topics", icon: Rss, end: false },
  { to: "/admin/pipeline", label: "Pipeline", icon: TreeStructure, end: false },
  { to: "/admin/accounts", label: "Accounts", icon: UsersThree, end: false },
  { to: "/admin/reports", label: "Reports", icon: Flag, end: false },
  { to: "/admin/insights", label: "Insights", icon: ChartBar, end: false },
  { to: "/admin/advertising", label: "Advertising", icon: Megaphone, end: false },
  { to: "/admin/developer", label: "Developer", icon: Wrench, end: false },
] as const;

const loading = <p className="settings-help admin-loading loading-state" role="status"><Loader placement="panel" />Opening administration</p>;

export function AdminLayout() {
  const shell = useShell();
  const { pathname } = useLocation();
  const scroller = useRef<HTMLDivElement>(null), content = useRef<HTMLDivElement>(null), nav = useRef<HTMLElement>(null), placed = useRef(false);
  const still = useReducedMotion();
  useTabContentMotion(content, scroller, { tab: pathname, index: areas.findIndex(area => area.to === pathname), axis: "y" });
  // On a phone the areas are one scrolling strip; keep the current one in view.
  // Only the strip scrolls (never the page), instantly on arrival and with reduced motion.
  useLayoutEffect(() => {
    const strip = nav.current, active = strip?.querySelector<HTMLElement>('a[aria-current="page"]');
    if (!strip || !active || strip.scrollWidth <= strip.clientWidth) return;
    const box = active.getBoundingClientRect(), frame = strip.getBoundingClientRect();
    const left = strip.scrollLeft + box.left - frame.left - (strip.clientWidth - box.width) / 2;
    strip.scrollTo({ left: Math.max(0, left), behavior: still || !placed.current ? "auto" : "smooth" });
    placed.current = true;
  }, [pathname, shell.canAdmin, still]);
  if (!shell.canAdmin) return (
    <section className="page-message">
      <h1>Administrator access required</h1>
      <p>Ask an administrator for access, or return to listening.</p>
      <Link to="/">Back to listening</Link>
      <ReportProblemButton fromError />
    </section>
  );
  return (
    <div className="admin-area">
      <nav className="admin-nav" aria-label="Administration" ref={nav}>
        <p className="admin-nav-title">Admin</p>
        {areas.map(area => <NavLink key={area.to} to={area.to} end={area.end}><area.icon />{area.label}</NavLink>)}
      </nav>
      <div className="admin-area-panel page-width" ref={scroller}>
        <div className="admin-route-content" ref={content}>
          <Suspense fallback={loading}><Outlet context={shell} /></Suspense>
        </div>
      </div>
    </div>
  );
}


type Switch = { label: string; state: "on" | "off" | "unknown"; detail: string; to?: string; action?: string };

function useProductionSwitches(stationId?: string): { switches: Switch[]; failed: boolean } {
  const [news, setNews] = useState<NewsStatus | null>(null);
  const [production, setProduction] = useState<ProductionStatus | null>(null);
  const [failed, setFailed] = useState(false);
  useEffect(() => {
    const controller = new AbortController();
    setFailed(false);
    void Promise.all([api.newsStatus(controller.signal, stationId), feedbackAPI.production(controller.signal)])
      .then(([nextNews, nextProduction]) => { if (!controller.signal.aborted) { setNews(nextNews); setProduction(nextProduction); } })
      .catch(() => { if (!controller.signal.aborted) setFailed(true); });
    return () => controller.abort();
  }, [stationId]);
  const unknown = failed ? "Status could not be loaded." : "Checking…";
  const limits = production?.report.policy.limits;
  const now = Date.now();
  const windowOpen = production?.report.usage_limits?.configured || !!limits && Date.parse(limits.period_start) <= now && now < Date.parse(limits.period_end);
  return { switches: [
    {
      label: "Feed worker",
      state: !news ? "unknown" : news.enabled ? "on" : "off",
      detail: !news ? unknown : news.enabled ? "" : "Automatic feed checks are off. Ask the operator to enable them.",
    },
    {
      label: "Usage limits",
      state: !production ? "unknown" : !production.controls_enabled ? "on" : (production.report.usage_limits?.configured || hasDollarBudgets(limits)) && windowOpen && !production.report.totals.unknown_charge && (production.report.usage_limits ? production.report.usage_limits.total_microusd - production.report.usage_limits.spent_microusd : production.report.remaining_microusd) > 0 ? "on" : "off",
      detail: !production ? unknown : !production.controls_enabled
        ? "Usage limits are unavailable in local mode."
        : production.report.usage_limits?.configured ? `${formatMicroUSD(Math.max(0, production.report.usage_limits.total_microusd - production.report.usage_limits.spent_microusd))} left this week.` : !limits || !hasDollarBudgets(limits) ? "Set weekly limits before making new audio."
        : !windowOpen ? `The saved limit period has ended (${new Date(limits.period_start).toLocaleString()} – ${new Date(limits.period_end).toLocaleString()}).`
        : production.report.totals.unknown_charge ? "Earlier calls have no cost estimate. Review Usage limits."
        : `${formatMicroUSD(production.report.remaining_microusd)} left until ${new Date(limits!.period_end).toLocaleString()}.`,
      ...(production?.controls_enabled ? { to: "/admin/usage-limits", action: "Usage limits" } : {}),
    },
    {
      label: "Production switch",
      state: !production ? "unknown" : !production.controls_enabled || !production.report.policy.stopped ? "on" : "off",
      detail: !production ? unknown : !production.controls_enabled ? "Production Stop is unavailable in local mode." : production.report.policy.stopped ? "" : "Allows new stories to be prepared.",
      ...(production?.controls_enabled ? { to: "/admin/usage-limits", action: production.report.policy.stopped ? "Resume production" : "Stop production" } : {}),
    },
  ], failed };
}

export function AdminOverview() {
  const shell = useShell();
  const still = useReducedMotion();
  const { switches, failed } = useProductionSwitches(shell.channel?.id);
  const station = shell.channel;
  const shortcuts = [
    { to: station ? studioPath(station.id) : "/stations", title: station ? `${station.name} Studio` : "Station Studio" },
    { to: "/admin/sources", title: "Sources & topics" },
    { to: "/admin/pipeline", title: "Pipeline" },
    { to: "/admin/accounts", title: "Accounts" },
    { to: "/admin/reports", title: "Reports" },
    { to: "/admin/insights", title: "Insights" },
  ];
  return (
    <section className="admin-overview">
      <PageHeader title="Overview" actions={failed ? <ReportProblemButton fromError /> : undefined} />
      <ol className="admin-switches" aria-label="Production switches">
        {switches.map(item => (
          <li key={item.label} data-state={item.state}>
            <span className="admin-switch-state">{item.state === "on" ? "On" : item.state === "off" ? "Off" : "—"}</span>
            <div><h2>{item.label}</h2>{item.detail && <p>{item.detail}</p>}</div>
            {item.to && <Link to={item.to}>{item.action}<ArrowRight /></Link>}
          </li>
        ))}
      </ol>
      <div className="admin-shortcuts">
        {shortcuts.map(item => <Link key={item.to} to={item.to} viewTransition={!still && !item.to.startsWith("/admin")}><strong>{item.title}</strong><ArrowRight /></Link>)}
      </div>
    </section>
  );
}

export function AdminProduction() {
  const shell = useShell();
  return (
    <section className="system-settings-page">
      <PageHeader title="Production" />
      <UsageSettings channel={shell.channel} modelRevision={0} />
    </section>
  );
}

export function AdminUsageLimits() {
  return <section className="system-settings-page"><PageHeader title="Usage limits" /><ProductionControls /></section>;
}

export function AdminAI() {
  const shell = useShell();
  return <section className="system-settings-page system-ai-page">
    <PageHeader title="AI" status="Models, providers and request limits for each operation." />
    <div className="page-sections"><ProductionControls summaryOnly /><ProductionModelSettings onSaved={shell.modelsSaved} /></div>
  </section>;
}

export function AdminAdvertising() {
  return <AdvertisingSettings readOnly={!betaFeatures.advertising} />;
}

export function AdminSources() {
  const shell = useShell();
  return <AdminStudio channel={shell.channel} onCatalogSaved={shell.catalogSaved} tabs={["sources", "topics"]} title="Sources & topics" />;
}

export function AdminPipeline() {
  const shell = useShell();
  const [params] = useSearchParams();
  const kind = params.get("inspect"), id = params.get("record");
  const inspect: { kind: "story" | "report" | "fetch" | "edition"; id: string } | undefined = id && (kind === "story" || kind === "report" || kind === "fetch" || kind === "edition") ? { kind, id } : undefined;
  const selected = params.get("station");
  const channel = selected ? shell.channels.find(channel => channel.id === selected) || null : shell.channel;
  return <AdminStudio channel={channel} inspect={inspect} onCatalogSaved={shell.catalogSaved} tabs={["pipeline", "map", "editions"]} title="Pipeline" />;
}

// These components carry their own page heading and primary action.
export function AdminAccountsPage() {
  const shell = useShell();
  // Without sign-in every browser is its own listener, so the server keeps no accounts.
  if (shell.session.mode === "local") return (
    <section className="system-settings-page">
      <PageHeader title="Accounts" />
      <p className="admin-disabled-note" role="note">Accounts require invited sign-in.</p>
    </section>
  );
  return <AdminAccounts />;
}

export function AdminReports() {
  const { reportId } = useParams();
  return <FeedbackAdmin reportId={reportId} />;
}

export function AdminInsightsPage() {
  const shell = useShell();
  return <AdminInsights stations={shell.channels} />;
}
