import { BrowserRouter, Link, Navigate, Route, Routes, useParams } from "react-router-dom";
import { AppShell } from "./components/AppShell";
import { Account } from "./pages/Account";
import { AdminOrgs, AdminOverview, AdminRepositories, AdminUsers } from "./pages/Admin";
import { CLILogin } from "./pages/CLILogin";
import { Digests } from "./pages/Digests";
import { FollowUps } from "./pages/FollowUps";
import { GitHubApps } from "./pages/GitHubApps";
import { Home } from "./pages/Home";
import { Login } from "./pages/Login";
import { Members } from "./pages/Members";
import { ModelCredentials } from "./pages/ModelCredentials";
import { NewOrg } from "./pages/NewOrg";
import { Prompts } from "./pages/Prompts";
import { Repositories } from "./pages/Repositories";
import { RunDetail } from "./pages/RunDetail";
import { Runners } from "./pages/Runners";
import { Rules } from "./pages/Rules";
import { Runs } from "./pages/Runs";
import { Settings } from "./pages/Settings";
import { Setup } from "./pages/Setup";
import { Skills } from "./pages/Skills";
import { Issues, PullRequests } from "./pages/Tracker";

/** The Pull requests page became Follow-ups; old links still arrive here. */
function PullRequestsMoved() {
  const { org } = useParams();
  return <Navigate to={`/orgs/${encodeURIComponent(org ?? "")}/follow-ups`} replace />;
}

function NotFound() {
  return (
    <div className="empty">
      <h1>Page not found</h1>
      <p className="muted">Nothing lives at this address.</p>
      <Link className="btn" to="/">
        Go home
      </Link>
    </div>
  );
}

export function App() {
  return (
    <BrowserRouter>
      <Routes>
        <Route path="/login" element={<Login />} />
        <Route element={<AppShell />}>
          <Route path="/" element={<Home />} />
          <Route path="/orgs/new" element={<NewOrg />} />
          <Route path="/orgs/:org/setup" element={<Setup />} />
          <Route path="/orgs/:org/runs" element={<Runs />} />
          <Route path="/orgs/:org/runs/:id" element={<RunDetail />} />
          <Route path="/orgs/:org/follow-ups" element={<FollowUps />} />
          <Route path="/orgs/:org/pull-requests" element={<PullRequestsMoved />} />
          <Route path="/orgs/:org/digests" element={<Digests />} />
          <Route path="/orgs/:org/rules" element={<Rules />} />
          <Route path="/orgs/:org/prompts" element={<Prompts />} />
          <Route path="/orgs/:org/skills" element={<Skills />} />
          <Route path="/orgs/:org/runners" element={<Runners />} />
          <Route path="/orgs/:org/repositories" element={<Repositories />} />
          <Route path="/orgs/:org/github-apps" element={<GitHubApps />} />
          <Route path="/orgs/:org/issues" element={<Issues />} />
          <Route path="/orgs/:org/pulls" element={<PullRequests />} />
          <Route path="/orgs/:org/model-credentials" element={<ModelCredentials />} />
          <Route path="/orgs/:org/members" element={<Members />} />
          <Route path="/orgs/:org/settings" element={<Settings />} />
          <Route path="/account" element={<Account />} />
          <Route path="/admin" element={<AdminOverview />} />
          <Route path="/admin/users" element={<AdminUsers />} />
          <Route path="/admin/orgs" element={<AdminOrgs />} />
          <Route path="/admin/repositories" element={<AdminRepositories />} />
          <Route path="/cli/login" element={<CLILogin />} />
          <Route path="*" element={<NotFound />} />
        </Route>
      </Routes>
    </BrowserRouter>
  );
}
