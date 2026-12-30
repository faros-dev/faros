import { request } from "./client";
import type {
  V1AdminOverview,
  V1ListAdminOrgsResponse,
  V1ListAdminRepositoriesResponse,
  V1ListAdminUsersResponse,
  V1APIToken,
  V1AuthConfig,
  V1CLILogin,
  V1Connection,
  V1Digest,
  V1DigestDelivery,
  V1DigestItem,
  V1DigestSpec,
  V1ListDigestDeliveriesResponse,
  V1ListDigestItemsResponse,
  V1ListDigestsResponse,
  V1RunDigestResponse,
  V1ConnectionCheck,
  V1ConnectionScope,
  V1CreateRunnerResponse,
  V1Installation,
  V1ListAPITokensResponse,
  V1ListConnectionsResponse,
  V1ListInstallationsResponse,
  V1ListRepositoriesResponse,
  V1ListWebhookDeliveriesResponse,
  V1ListMembersResponse,
  V1ListModelCredentialsResponse,
  V1ModelCredential,
  ModelCredentialAuthScheme,
  V1ModelCredentialKind,
  V1ListOrgsResponse,
  V1ListPromptsResponse,
  V1ListRulesResponse,
  V1ListSkillsResponse,
  V1PreviewReviewResponse,
  V1Prompt,
  V1Rule,
  V1RuleAction,
  V1RuleMatch,
  V1Skill,
  V1SkillSource,
  V1ListRunLogResponse,
  V1ListRunnersResponse,
  V1ListRunsResponse,
  V1Member,
  V1Org,
  V1Repository,
  V1Role,
  V1Run,
  V1ListOwnedPullRequestsResponse,
  V1OwnedPullRequest,
  V1FollowUp,
  V1ListFollowUpsResponse,
  V1RunLogEntry,
  V1Runner,
  V1StartGitHubAppManifestResponse,
  V1StartInstallationResponse,
  V1User,
  V1WebhookDelivery,
  V1ItemKind,
  V1ItemState,
  V1ListItemsResponse,
  V1ListSavedViewsResponse,
  V1SavedView,
  V1SavedViewPage,
} from "./schema";

export type {
  V1Item as Item,
  V1ItemKind as ItemKind,
  V1ItemLabel as ItemLabel,
  V1ItemReview as ItemReview,
  V1ItemState as ItemState,
  V1ListItemsResponse as ItemList,
  V1ReviewState as ReviewState,
  V1SavedView as SavedView,
  V1SavedViewPage as SavedViewPage,
  V1TrackedRepository as TrackedRepository,
  V1AdminDay as AdminDay,
  V1AdminOverview as AdminOverview,
  V1Digest as Digest,
  V1DigestMessageLine as DigestMessageLine,
  V1DigestSpec as DigestSpec,
  V1DigestItem as DigestItem,
  V1DigestDelivery as DigestDelivery,
  V1DigestRepository as DigestRepository,
  V1DigestSchedule as DigestSchedule,
  V1DigestFormat as DigestFormat,
  V1RunDigestResponse as RunDigestResponse,
  V1Connection as Connection,
  V1ConnectionCheck as ConnectionCheck,
  V1PermissionCheck as PermissionCheck,
  V1EventCheck as EventCheck,
  V1InstallationCheck as InstallationCheck,
  V1GitHubAppRequirements as GitHubAppRequirements,
  V1ConnectionScope as ConnectionScope,
  V1Installation as Installation,
  V1ListConnectionsResponse as ConnectionList,
  V1Repository as Repository,
  V1WebhookDelivery as WebhookDelivery,
  V1WebhookDeliveryStatus as WebhookDeliveryStatus,
  V1APIToken as APIToken,
  V1AuthConfig as AuthConfig,
  V1CLILogin as CLILogin,
  V1CreateRunnerResponse as CreateRunnerResponse,
  V1Member as Member,
  V1ModelCredential as ModelCredential,
  ModelCredentialAuthScheme,
  V1ListPromptsResponse as PromptList,
  V1PreviewReviewResponse as ReviewPreview,
  V1Prompt as Prompt,
  V1Rule as Rule,
  V1RuleAction as RuleAction,
  V1RuleMatch as RuleMatch,
  V1Skill as Skill,
  V1SkillSource as SkillSource,
  V1Org as Org,
  V1Role as Role,
  V1Run as Run,
  V1OwnedPullRequest as OwnedPullRequest,
  V1FollowUp as FollowUp,
  V1RunFinding as RunFinding,
  V1RunLogEntry as RunLogEntry,
  V1RunStatus as RunStatus,
  V1RunKind as RunKind,
  RunTrigger,
  FindingSeverity,
  V1Runner as Runner,
  V1RunnerStatus as RunnerStatus,
  V1User as User,
} from "./schema";

const seg = encodeURIComponent;

/** Everything a rule consists of besides its identity and position. UpdateRule replaces all of it. */
export interface RuleBody {
  name: string;
  enabled: boolean;
  match: V1RuleMatch;
  action: V1RuleAction;
}

/** The editable fields of a runner. An empty modelCredentialId means the organization's default. */
export interface RunnerBody {
  name: string;
  labels: string[];
  maxParallel: number;
  deepDive?: boolean;
  modelCredentialId?: string;
}

/** The editable fields of a model credential. UpdateModelCredential replaces all of them. */
export interface ModelCredentialBody {
  name: string;
  baseUrl: string;
  authScheme: ModelCredentialAuthScheme;
  model: string;
  /** Empty keeps the stored secret on update. */
  secret: string;
  isDefault: boolean;
}

/** Credentials of an existing GitHub App. On update, an empty value keeps what is stored. */
export interface GitHubAppCredentials {
  privateKey: string;
  clientId: string;
  clientSecret: string;
  webhookSecret: string;
}

export const api = {
  authConfig: () => request<V1AuthConfig>("GET", "/api/v1/auth/config"),
  me: () => request<V1User>("GET", "/api/v1/me"),

  // The whole instance; only for the server's admin users.
  adminOverview: () => request<V1AdminOverview>("GET", "/api/v1/admin/overview"),
  adminUsers: () => request<V1ListAdminUsersResponse>("GET", "/api/v1/admin/users"),
  adminOrgs: () => request<V1ListAdminOrgsResponse>("GET", "/api/v1/admin/orgs"),
  adminRepositories: () => request<V1ListAdminRepositoriesResponse>("GET", "/api/v1/admin/repositories"),
  logout: () => request<object>("POST", "/api/v1/auth/logout"),

  listTokens: async (): Promise<V1APIToken[]> =>
    (await request<V1ListAPITokensResponse>("GET", "/api/v1/me/tokens")).tokens ?? [],
  deleteToken: (id: string) => request<object>("DELETE", `/api/v1/me/tokens/${seg(id)}`),

  getCLILogin: (code: string) => request<V1CLILogin>("GET", `/api/v1/cli/logins/${seg(code)}`),
  approveCLILogin: (code: string) => request<V1CLILogin>("POST", `/api/v1/cli/logins/${seg(code)}:approve`),

  listOrgs: async (): Promise<V1Org[]> => (await request<V1ListOrgsResponse>("GET", "/api/v1/orgs")).orgs ?? [],
  createOrg: (slug: string, name: string) => request<V1Org>("POST", "/api/v1/orgs", { slug, name }),
  getOrg: (org: string) => request<V1Org>("GET", `/api/v1/orgs/${seg(org)}`),
  updateOrg: (
    org: string,
    body: { name: string; maxConcurrentRuns: number; queueTimeoutSeconds: number; trustedForkLogins: string[] },
  ) =>
    request<V1Org>("PATCH", `/api/v1/orgs/${seg(org)}`, body),
  deleteOrg: (org: string) => request<object>("DELETE", `/api/v1/orgs/${seg(org)}?confirmSlug=${seg(org)}`),

  listMembers: async (org: string): Promise<V1Member[]> =>
    (await request<V1ListMembersResponse>("GET", `/api/v1/orgs/${seg(org)}/members`)).members ?? [],
  addMember: (org: string, login: string, role: V1Role) =>
    request<V1Member>("POST", `/api/v1/orgs/${seg(org)}/members`, { login, role }),
  updateMember: (org: string, userId: string, role: V1Role) =>
    request<V1Member>("PATCH", `/api/v1/orgs/${seg(org)}/members/${seg(userId)}`, { role }),
  removeMember: (org: string, userId: string) =>
    request<object>("DELETE", `/api/v1/orgs/${seg(org)}/members/${seg(userId)}`),

  listRunners: async (org: string): Promise<V1Runner[]> =>
    (await request<V1ListRunnersResponse>("GET", `/api/v1/orgs/${seg(org)}/runners`)).runners ?? [],
  /** The runners with what the server says about upgrading them. */
  listRunnersInfo: (org: string) => request<V1ListRunnersResponse>("GET", `/api/v1/orgs/${seg(org)}/runners`),
  createRunner: (org: string, body: RunnerBody) =>
    request<V1CreateRunnerResponse>("POST", `/api/v1/orgs/${seg(org)}/runners`, body),
  updateRunner: (org: string, id: string, body: RunnerBody) =>
    request<V1Runner>("PATCH", `/api/v1/orgs/${seg(org)}/runners/${seg(id)}`, body),
  regenerateRunnerToken: (org: string, id: string) =>
    request<V1CreateRunnerResponse>("POST", `/api/v1/orgs/${seg(org)}/runners/${seg(id)}:regenerateToken`),
  deleteRunner: (org: string, id: string) => request<object>("DELETE", `/api/v1/orgs/${seg(org)}/runners/${seg(id)}`),

  listModelCredentials: async (org: string): Promise<V1ModelCredential[]> =>
    (await request<V1ListModelCredentialsResponse>("GET", `/api/v1/orgs/${seg(org)}/model-credentials`)).credentials ??
    [],
  createModelCredential: (org: string, body: ModelCredentialBody) =>
    request<V1ModelCredential>("POST", `/api/v1/orgs/${seg(org)}/model-credentials`, {
      ...body,
      kind: "KIND_ANTHROPIC" satisfies V1ModelCredentialKind,
    }),
  updateModelCredential: (org: string, id: string, body: ModelCredentialBody) =>
    request<V1ModelCredential>("PATCH", `/api/v1/orgs/${seg(org)}/model-credentials/${seg(id)}`, body),
  deleteModelCredential: (org: string, id: string) =>
    request<object>("DELETE", `/api/v1/orgs/${seg(org)}/model-credentials/${seg(id)}`),

  listConnections: (org: string) =>
    request<V1ListConnectionsResponse>("GET", `/api/v1/orgs/${seg(org)}/code-providers/connections`),
  startGitHubAppManifest: (org: string, body: { scope: V1ConnectionScope; githubOwner: string; appName: string }) =>
    request<V1StartGitHubAppManifestResponse>("POST", `/api/v1/orgs/${seg(org)}/code-providers/github:startManifest`, body),
  connectGitHubApp: (org: string, body: GitHubAppCredentials & { scope: V1ConnectionScope; appId: string }) =>
    request<V1Connection>("POST", `/api/v1/orgs/${seg(org)}/code-providers/github:connect`, body),
  updateGitHubApp: (org: string, id: string, body: GitHubAppCredentials) =>
    request<V1Connection>("PATCH", `/api/v1/orgs/${seg(org)}/code-providers/connections/${seg(id)}`, body),
  connectGitHubUser: (org: string, body: { token: string; triggerLogins: string[]; triggerLabels: string[]; pollIntervalSeconds: number }) =>
    request<V1Connection>("POST", `/api/v1/orgs/${seg(org)}/code-providers/github:connectUser`, body),
  /**
   * An empty token keeps the stored one; the logins and labels replace the lists. A polling interval of 0 keeps the current
   * one; any other value sets it and forgets an earlier rate limit.
   */
  updateGitHubUser: (
    org: string,
    id: string,
    body: { token: string; triggerLogins: string[]; triggerLabels: string[]; pollIntervalSeconds: number },
  ) =>
    request<V1Connection>("PATCH", `/api/v1/orgs/${seg(org)}/code-providers/user-connections/${seg(id)}`, body),
  checkConnection: (org: string, id: string) =>
    request<V1ConnectionCheck>("GET", `/api/v1/orgs/${seg(org)}/code-providers/connections/${seg(id)}:check`),
  deleteConnection: (org: string, id: string) =>
    request<object>("DELETE", `/api/v1/orgs/${seg(org)}/code-providers/connections/${seg(id)}`),
  startInstallation: (org: string, connectionId: string) =>
    request<V1StartInstallationResponse>(
      "POST",
      `/api/v1/orgs/${seg(org)}/code-providers/connections/${seg(connectionId)}:install`,
    ),

  listInstallations: async (org: string): Promise<V1Installation[]> =>
    (await request<V1ListInstallationsResponse>("GET", `/api/v1/orgs/${seg(org)}/code-providers/installations`))
      .installations ?? [],
  syncInstallation: (org: string, id: string) =>
    request<V1Installation>("POST", `/api/v1/orgs/${seg(org)}/code-providers/installations/${seg(id)}:sync`),
  deleteInstallation: (org: string, id: string) =>
    request<object>("DELETE", `/api/v1/orgs/${seg(org)}/code-providers/installations/${seg(id)}`),

  listRepositories: async (org: string): Promise<V1Repository[]> =>
    (await request<V1ListRepositoriesResponse>("GET", `/api/v1/orgs/${seg(org)}/repositories`)).repositories ?? [],
  /** Only the settings given are changed. */
  updateRepository: (
    org: string,
    id: string,
    change: { enabled?: boolean; autoReview?: boolean; followUpIssues?: boolean; itemsTracked?: boolean },
  ) => request<V1Repository>("PATCH", `/api/v1/orgs/${seg(org)}/repositories/${seg(id)}`, change),

  /** The copied issues or pull requests of every tracked repository. No states means open only. */
  listItems: (org: string, kind: V1ItemKind, states: V1ItemState[] = []) => {
    const q = new URLSearchParams({ kind });
    for (const s of states) q.append("states", s);
    return request<V1ListItemsResponse>("GET", `/api/v1/orgs/${seg(org)}/items?${q}`);
  },
  /** Asks for tracked repositories to be read again now. No IDs means all of them. */
  syncItems: (org: string, repositoryIds: string[] = []) =>
    request<object>("POST", `/api/v1/orgs/${seg(org)}/items:sync`, { repositoryIds }),
  listSavedViews: async (org: string): Promise<V1SavedView[]> =>
    (await request<V1ListSavedViewsResponse>("GET", `/api/v1/orgs/${seg(org)}/saved-views`)).views ?? [],
  createSavedView: (org: string, view: { page: V1SavedViewPage; name: string; query: string; pinned?: boolean }) =>
    request<V1SavedView>("POST", `/api/v1/orgs/${seg(org)}/saved-views`, view),
  updateSavedView: (org: string, id: string, change: { name?: string; query?: string; pinned?: boolean }) =>
    request<V1SavedView>("PATCH", `/api/v1/orgs/${seg(org)}/saved-views/${seg(id)}`, change),
  deleteSavedView: (org: string, id: string) =>
    request<object>("DELETE", `/api/v1/orgs/${seg(org)}/saved-views/${seg(id)}`),

  /** Adds a repository by hand to a GitHub account connection. `repository` is owner/name or a GitHub URL. */
  importRepository: (org: string, connectionId: string, repository: string) =>
    request<V1Repository>(
      "POST",
      `/api/v1/orgs/${seg(org)}/code-providers/connections/${seg(connectionId)}/repositories`,
      { repository },
    ),
  deleteRepository: (org: string, id: string) => request<object>("DELETE", `/api/v1/orgs/${seg(org)}/repositories/${seg(id)}`),

  listDigests: async (org: string): Promise<V1Digest[]> =>
    (await request<V1ListDigestsResponse>("GET", `/api/v1/orgs/${seg(org)}/digests`)).digests ?? [],
  getDigest: (org: string, id: string) => request<V1Digest>("GET", `/api/v1/orgs/${seg(org)}/digests/${seg(id)}`),
  createDigest: (org: string, spec: V1DigestSpec) => request<V1Digest>("POST", `/api/v1/orgs/${seg(org)}/digests`, spec),
  updateDigest: (org: string, id: string, spec: V1DigestSpec) =>
    request<V1Digest>("PATCH", `/api/v1/orgs/${seg(org)}/digests/${seg(id)}`, spec),
  deleteDigest: (org: string, id: string) => request<object>("DELETE", `/api/v1/orgs/${seg(org)}/digests/${seg(id)}`),
  runDigest: (org: string, id: string) =>
    request<V1RunDigestResponse>("POST", `/api/v1/orgs/${seg(org)}/digests/${seg(id)}:run`, {}),
  listDigestItems: async (org: string, id: string): Promise<V1DigestItem[]> =>
    (await request<V1ListDigestItemsResponse>("GET", `/api/v1/orgs/${seg(org)}/digests/${seg(id)}/items`)).items ?? [],
  listDigestDeliveries: async (org: string, id: string): Promise<V1DigestDelivery[]> =>
    (await request<V1ListDigestDeliveriesResponse>("GET", `/api/v1/orgs/${seg(org)}/digests/${seg(id)}/deliveries`))
      .deliveries ?? [],

  listRuns: async (org: string): Promise<V1Run[]> =>
    (await request<V1ListRunsResponse>("GET", `/api/v1/orgs/${seg(org)}/runs`)).runs ?? [],
  getRun: (org: string, id: string) => request<V1Run>("GET", `/api/v1/orgs/${seg(org)}/runs/${seg(id)}`),
  listRunLog: async (org: string, id: string, afterSeq: number): Promise<V1RunLogEntry[]> =>
    (
      await request<V1ListRunLogResponse>(
        "GET",
        `/api/v1/orgs/${seg(org)}/runs/${seg(id)}/log?afterSeq=${afterSeq}`,
      )
    ).entries ?? [],
  /** `runnerIds` limits the review to those runners; empty means any runner. */
  createRun: (org: string, repositoryId: string, pullRequestNumber: number, runnerIds: string[] = []) =>
    request<V1Run>("POST", `/api/v1/orgs/${seg(org)}/runs`, { repositoryId, pullRequestNumber, runnerIds }),
  cancelRun: (org: string, id: string) => request<V1Run>("POST", `/api/v1/orgs/${seg(org)}/runs/${seg(id)}:cancel`),
  deleteRun: (org: string, id: string) => request<object>("DELETE", `/api/v1/orgs/${seg(org)}/runs/${seg(id)}`),
  retryRun: (org: string, id: string) => request<V1Run>("POST", `/api/v1/orgs/${seg(org)}/runs/${seg(id)}:retry`),
  listOwnedPullRequests: async (org: string): Promise<V1OwnedPullRequest[]> =>
    (await request<V1ListOwnedPullRequestsResponse>("GET", `/api/v1/orgs/${seg(org)}/pull-requests`)).pullRequests ?? [],
  releaseOwnedPullRequest: (org: string, id: string) =>
    request<object>("POST", `/api/v1/orgs/${seg(org)}/pull-requests/${seg(id)}:release`),
  listFollowUps: async (org: string): Promise<V1FollowUp[]> =>
    (await request<V1ListFollowUpsResponse>("GET", `/api/v1/orgs/${seg(org)}/follow-ups`)).followUps ?? [],
  createFollowUp: (org: string, repositoryId: string, pullRequestNumber: number, task: string) =>
    request<V1FollowUp>("POST", `/api/v1/orgs/${seg(org)}/follow-ups`, { repositoryId, pullRequestNumber, task }),
  dropFollowUp: (org: string, id: string) => request<object>("POST", `/api/v1/orgs/${seg(org)}/follow-ups/${seg(id)}:drop`),

  listPrompts: (org: string) => request<V1ListPromptsResponse>("GET", `/api/v1/orgs/${seg(org)}/prompts`),
  createPrompt: (org: string, name: string, instructions: string) =>
    request<V1Prompt>("POST", `/api/v1/orgs/${seg(org)}/prompts`, { name, instructions }),
  updatePrompt: (org: string, id: string, name: string, instructions: string) =>
    request<V1Prompt>("PATCH", `/api/v1/orgs/${seg(org)}/prompts/${seg(id)}`, { name, instructions }),
  deletePrompt: (org: string, id: string) => request<object>("DELETE", `/api/v1/orgs/${seg(org)}/prompts/${seg(id)}`),

  listSkills: async (org: string): Promise<V1Skill[]> =>
    (await request<V1ListSkillsResponse>("GET", `/api/v1/orgs/${seg(org)}/skills`)).skills ?? [],
  getSkill: (org: string, id: string) => request<V1Skill>("GET", `/api/v1/orgs/${seg(org)}/skills/${seg(id)}`),
  createSkill: (org: string, body: { name: string; description: string; files: V1SkillSource[] }) =>
    request<V1Skill>("POST", `/api/v1/orgs/${seg(org)}/skills`, body),
  updateSkill: (org: string, id: string, body: { description: string; files: V1SkillSource[] }) =>
    request<V1Skill>("PATCH", `/api/v1/orgs/${seg(org)}/skills/${seg(id)}`, body),
  deleteSkill: (org: string, id: string) => request<object>("DELETE", `/api/v1/orgs/${seg(org)}/skills/${seg(id)}`),

  listRules: async (org: string): Promise<V1Rule[]> =>
    (await request<V1ListRulesResponse>("GET", `/api/v1/orgs/${seg(org)}/rules`)).rules ?? [],
  createRule: (org: string, body: RuleBody) => request<V1Rule>("POST", `/api/v1/orgs/${seg(org)}/rules`, body),
  updateRule: (org: string, id: string, body: RuleBody) =>
    request<V1Rule>("PATCH", `/api/v1/orgs/${seg(org)}/rules/${seg(id)}`, body),
  deleteRule: (org: string, id: string) => request<object>("DELETE", `/api/v1/orgs/${seg(org)}/rules/${seg(id)}`),
  reorderRules: (org: string, ids: string[]) =>
    request<V1ListRulesResponse>("POST", `/api/v1/orgs/${seg(org)}/rules:reorder`, { ids }),
  previewReview: (org: string, repositoryId: string, pullRequestNumber: number) =>
    request<V1PreviewReviewResponse>("POST", `/api/v1/orgs/${seg(org)}/rules:preview`, {
      repositoryId,
      pullRequestNumber,
    }),

  listWebhookDeliveries: async (org: string): Promise<V1WebhookDelivery[]> =>
    (await request<V1ListWebhookDeliveriesResponse>("GET", `/api/v1/orgs/${seg(org)}/code-providers/deliveries`))
      .deliveries ?? [],
};
