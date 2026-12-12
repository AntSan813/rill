import { createContext, useContext, useEffect, useState } from "react";
import { createBrowserRouter, Link, Navigate, Outlet } from "react-router";
import { RouterProvider } from "react-router/dom";
import { Shell } from "@/shell";
import { PageError, RootError } from "@/components/page-error";
import { useShell } from "@/shell-context";
import { ListenPage } from "@/pages/listen";
import { StoriesPage } from "@/pages/stories";
import { StationsPage } from "@/pages/stations";
import { ListeningPage, PreferencesPage } from "@/pages/you";
import { DeveloperSettings } from "@/components/developer-settings";
import { AdminAccountsPage, AdminAdvertising, AdminAI, AdminInsightsPage, AdminLayout, AdminOverview, AdminPipeline, AdminProduction, AdminReports, AdminSources, AdminUsageLimits } from "@/pages/admin";
import { canonicalizeSharedLinkURL } from "@/lib/share-links";
import { isAdministrator } from "@/lib/access";
import { setAdminMode } from "@/lib/api";
import type { ActiveSession } from "@/lib/session";
import { setClientErrorRoute } from "@/lib/client-errors";
import { ListenerReporterProvider, ReportProblemButton } from "@/components/listener-reporter";

type Account = { session: ActiveSession; onSignOut: () => void };
// Routes are created once per account; the account itself can refresh underneath them.
const AccountContext = createContext<Account | null>(null);

function ShellRoute() {
  const account = useContext(AccountContext)!;
  return <Shell session={account.session} onSignOut={account.onSignOut} />;
}

function NotFound() {
  return <section className="page-message"><h1>This page doesn't exist.</h1><p>The address may be mistyped, or the page may have moved.</p><Link to="/">Back to listening</Link><ReportProblemButton fromError /></section>;
}

function PageLayout() {
  return <Outlet context={useShell()} />;
}

function DeveloperPage() {
  const shell = useShell();
  return <DeveloperSettings onSaved={shell.modelsSaved} />;
}

const routes = [{
  element: <ShellRoute />,
  errorElement: <RootError />,
  children: [{
    element: <PageLayout />,
    errorElement: <PageError />,
    children: [
      { index: true, element: <ListenPage /> },
      { path: "sign-in", element: <Navigate to="/" replace /> },
      { path: "stories", element: <StoriesPage /> },
      { path: "stations", element: <StationsPage /> },
      { path: "stations/:stationId", element: <StationsPage /> },
      { path: "stations/:stationId/stories", element: <StationsPage view="stories" /> },
      { path: "stations/:stationId/studio/:section?", element: <StationsPage view="studio" /> },
      // Source browsing and connector UI load only when this route is opened.
      // Keep their modules and styles out of station startup and playback.
      { path: "sources", lazy: async () => ({ Component: (await import("@/pages/sources")).SourcesPage }) },
      { path: "you", element: <ListeningPage /> },
      { path: "you/preferences", element: <PreferencesPage /> },
      { path: "you/budget", element: <Navigate to="/stations" replace /> },
      {
        path: "admin",
        element: <AdminLayout />,
        children: [
          { index: true, element: <AdminOverview /> },
          { path: "production", element: <AdminProduction /> },
          { path: "usage-limits", element: <AdminUsageLimits /> },
          { path: "ai", element: <AdminAI /> },
          { path: "sources", element: <AdminSources /> },
          { path: "pipeline", element: <AdminPipeline /> },
          { path: "accounts", element: <AdminAccountsPage /> },
          { path: "reports", element: <AdminReports /> },
          { path: "reports/:reportId", element: <AdminReports /> },
          { path: "insights", element: <AdminInsightsPage /> },
          { path: "advertising", element: <AdminAdvertising /> },
          { path: "developer", element: <DeveloperPage /> },
        ],
      },
      { path: "*", element: <NotFound /> },
    ],
  }],
}];

export default function AppRouter(account: Account) {
  const [router] = useState(() => {
    // Local requests carry administrator authority from the first page's first
    // request, matching an invited administrator, whose role always applies.
    setAdminMode(isAdministrator(account.session));
    canonicalizeSharedLinkURL();
    return createBrowserRouter(routes);
  });
  useEffect(() => {
    const updateRoute = () => {
      const paths = router.state.matches.map(match => match.route.path).filter(Boolean);
      setClientErrorRoute(paths.includes("*") ? "other" : `/${paths.join("/")}`);
    };
    updateRoute();
    const unsubscribe = router.subscribe(updateRoute);
    return () => { unsubscribe(); setClientErrorRoute("other"); };
  }, [router]);
  return <AccountContext.Provider value={account}><ListenerReporterProvider><RouterProvider router={router} /></ListenerReporterProvider></AccountContext.Provider>;
}
