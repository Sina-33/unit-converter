import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { Navigate, Route, HashRouter as Router, Routes } from "react-router-dom";

import { Shell } from "./components/Shell";
import { AuthProvider, useAuth } from "./providers/AuthProvider";
import { ThemeProvider } from "./providers/ThemeProvider";
import { ToastProvider } from "./providers/ToastProvider";

import { Approvals } from "./pages/Approvals";
import { Artifacts } from "./pages/Artifacts";
import { Audit } from "./pages/Audit";
import { Dashboard } from "./pages/Dashboard";
import { Diagnostics } from "./pages/Diagnostics";
import { DocumentDetail } from "./pages/DocumentDetail";
import { EvaluationDetail, Evaluations } from "./pages/Evaluations";
import { Knowledge } from "./pages/Knowledge";
import { MissionDetail } from "./pages/MissionDetail";
import { Missions } from "./pages/Missions";
import { NewMission } from "./pages/NewMission";
import { ReportDetail, Reports } from "./pages/Reports";
import { Settings } from "./pages/Settings";
import { SignIn } from "./pages/SignIn";
import { Tools } from "./pages/Tools";
import { Usage } from "./pages/Usage";

import "./i18n";
import "./styles/app.css";

const queryClient = new QueryClient({
  defaultOptions: {
    queries: {
      // Query keys are workspace-scoped and refetch policies are set per
      // query where staleness matters (missions poll, static lookups don't),
      // so a conservative global default is the right baseline.
      staleTime: 15_000,
      retry: 1,
      refetchOnWindowFocus: false,
    },
  },
});

/** Redirects to sign-in until a session is restored or established. */
function RequireAuth({ children }: { children: React.ReactNode }) {
  const { user, ready } = useAuth();
  if (!ready) return null;
  if (!user) return <Navigate to="/sign-in" replace />;
  return <>{children}</>;
}

function AppRoutes() {
  return (
    <Routes>
      <Route path="/sign-in" element={<SignIn />} />
      <Route
        element={
          <RequireAuth>
            <Shell />
          </RequireAuth>
        }
      >
        <Route path="/" element={<Dashboard />} />
        <Route path="/missions" element={<Missions />} />
        <Route path="/missions/new" element={<NewMission />} />
        <Route path="/missions/:missionId" element={<MissionDetail />} />
        <Route path="/approvals" element={<Approvals />} />
        <Route path="/knowledge" element={<Knowledge />} />
        <Route path="/knowledge/:documentId" element={<DocumentDetail />} />
        <Route path="/reports" element={<Reports />} />
        <Route path="/reports/:reportId" element={<ReportDetail />} />
        <Route path="/artifacts" element={<Artifacts />} />
        <Route path="/tools" element={<Tools />} />
        <Route path="/diagnostics" element={<Diagnostics />} />
        <Route path="/evaluations" element={<Evaluations />} />
        <Route path="/evaluations/:runId" element={<EvaluationDetail />} />
        <Route path="/usage" element={<Usage />} />
        <Route path="/audit" element={<Audit />} />
        <Route path="/settings" element={<Settings />} />
        <Route path="*" element={<Navigate to="/" replace />} />
      </Route>
    </Routes>
  );
}

/**
 * Root component.
 *
 * HashRouter rather than BrowserRouter: the production deployment serves this
 * as a static bundle behind a reverse proxy that also owns `/api`, and a hash
 * route needs no server-side rewrite rule to keep a deep link from 404ing on
 * refresh. Provider order matters — theme and toast have no dependency on
 * auth, but query and auth are coupled (the auth provider clears the query
 * cache on sign-out), so query sits outside auth.
 */
export function App() {
  return (
    <ThemeProvider>
      <QueryClientProvider client={queryClient}>
        <ToastProvider>
          <AuthProvider>
            <Router>
              <AppRoutes />
            </Router>
          </AuthProvider>
        </ToastProvider>
      </QueryClientProvider>
    </ThemeProvider>
  );
}
