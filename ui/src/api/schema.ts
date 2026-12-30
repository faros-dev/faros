/* eslint-disable */
/* tslint:disable */
// @ts-nocheck
/*
 * ---------------------------------------------------------------
 * ## THIS FILE WAS GENERATED VIA SWAGGER-TYPESCRIPT-API        ##
 * ##                                                           ##
 * ## AUTHOR: acacode                                           ##
 * ## SOURCE: https://github.com/acacode/swagger-typescript-api ##
 * ---------------------------------------------------------------
 */

/**
 *  - STATUS_PROCESSED: Acted on.
 *  - STATUS_IGNORED: Valid, but nothing to do for this event.
 * @default "STATUS_UNSPECIFIED"
 */
export type V1WebhookDeliveryStatus =
  | "STATUS_UNSPECIFIED"
  | "STATUS_PROCESSED"
  | "STATUS_IGNORED"
  | "STATUS_FAILED";

/** @default "SAVED_VIEW_PAGE_UNSPECIFIED" */
export type V1SavedViewPage =
  | "SAVED_VIEW_PAGE_UNSPECIFIED"
  | "SAVED_VIEW_PAGE_ISSUES"
  | "SAVED_VIEW_PAGE_PULL_REQUESTS";

/**
 *  - STATUS_PENDING: Created, not yet registered.
 *  - STATUS_ONLINE: Registered and connected.
 *  - STATUS_OFFLINE: Registered, not connected.
 * @default "STATUS_UNSPECIFIED"
 */
export type V1RunnerStatus =
  | "STATUS_UNSPECIFIED"
  | "STATUS_PENDING"
  | "STATUS_ONLINE"
  | "STATUS_OFFLINE";

/**
 *  - STATUS_QUEUED: Waiting for a runner. status_detail says why.
 *  - STATUS_SUCCEEDED: The review was posted.
 *  - STATUS_FAILED: The review could not be produced or posted. status_detail says why.
 *  - STATUS_CANCELLED: Stopped by a person.
 *  - STATUS_SUPERSEDED: Replaced by a run for a newer commit of the same pull request.
 * @default "STATUS_UNSPECIFIED"
 */
export type V1RunStatus =
  | "STATUS_UNSPECIFIED"
  | "STATUS_QUEUED"
  | "STATUS_RUNNING"
  | "STATUS_SUCCEEDED"
  | "STATUS_FAILED"
  | "STATUS_CANCELLED"
  | "STATUS_SUPERSEDED";

/**
 *  - KIND_REVIEW: A review of the pull request.
 *  - KIND_FOLLOW_UP: The reviewer's answer to something said to it on a pull request: a
 * reply in the thread of one of its comments, or a comment on the
 * conversation, either mentioning it. It has no findings: summary holds
 * the answer and review_url links
 * to it. When the answer was to open a pull request, that pull request
 * is owned_pull_request_id.
 *  - KIND_ITERATION: Work on a pull request the reviewer opened: fixing failed checks,
 * findings of its own review, or what people asked for there.
 *  - KIND_DIGEST: A digest's message: what needs a person in the repositories a digest
 * watches. It has no repository, no commit and no findings: summary
 * holds the message and digest_id names the digest.
 * @default "KIND_UNSPECIFIED"
 */
export type V1RunKind =
  | "KIND_UNSPECIFIED"
  | "KIND_REVIEW"
  | "KIND_FOLLOW_UP"
  | "KIND_ITERATION"
  | "KIND_DIGEST";

/** @default "ROLE_UNSPECIFIED" */
export type V1Role =
  | "ROLE_UNSPECIFIED"
  | "ROLE_MEMBER"
  | "ROLE_ADMIN"
  | "ROLE_OWNER";

/**
 * Where an open pull request stands, from its reviews and its labels
 * together. Repositories run by Prow say "approved" with the lgtm and approved
 * labels rather than with GitHub reviews, so both count.
 *
 *  - REVIEW_STATE_DRAFT: A draft, or labelled do-not-merge/work-in-progress.
 *  - REVIEW_STATE_BLOCKED: Held: another do-not-merge/ label, or needs-rebase.
 *  - REVIEW_STATE_CHANGES_REQUESTED: Someone's latest review asks for changes.
 *  - REVIEW_STATE_NEEDS_REVIEW: Nobody approved yet.
 *  - REVIEW_STATE_APPROVED: Approved by someone, but not yet everything merging takes.
 *  - REVIEW_STATE_READY: Approved as merging requires (lgtm and approved, or GitHub's review
 * decision), and no check is failing.
 * @default "REVIEW_STATE_UNSPECIFIED"
 */
export type V1ReviewState =
  | "REVIEW_STATE_UNSPECIFIED"
  | "REVIEW_STATE_DRAFT"
  | "REVIEW_STATE_BLOCKED"
  | "REVIEW_STATE_CHANGES_REQUESTED"
  | "REVIEW_STATE_NEEDS_REVIEW"
  | "REVIEW_STATE_APPROVED"
  | "REVIEW_STATE_READY";

/** @default "STATUS_UNSPECIFIED" */
export type V1PollCLILoginResponseStatus =
  | "STATUS_UNSPECIFIED"
  | "STATUS_PENDING"
  | "STATUS_APPROVED"
  | "STATUS_EXPIRED";

/**
 *  - KIND_ANTHROPIC: The Anthropic API, or a gateway that speaks it.
 * @default "KIND_UNSPECIFIED"
 */
export type V1ModelCredentialKind = "KIND_UNSPECIFIED" | "KIND_ANTHROPIC";

/**
 *  - ITEM_STATE_MERGED: Pull requests only.
 * @default "ITEM_STATE_UNSPECIFIED"
 */
export type V1ItemState =
  | "ITEM_STATE_UNSPECIFIED"
  | "ITEM_STATE_OPEN"
  | "ITEM_STATE_CLOSED"
  | "ITEM_STATE_MERGED";

/** @default "ITEM_KIND_UNSPECIFIED" */
export type V1ItemKind =
  | "ITEM_KIND_UNSPECIFIED"
  | "ITEM_KIND_ISSUE"
  | "ITEM_KIND_PULL_REQUEST";

/**
 * How the message is sent to the webhook.
 *
 *  - DIGEST_FORMAT_JSON: A JSON document with the items, signed with the secret.
 *  - DIGEST_FORMAT_SLACK: The shape Slack and Mattermost incoming webhooks take: {"text": ...}.
 *  - DIGEST_FORMAT_DISCORD: The shape Discord webhooks take: {"content": ...}, at most 2000
 * characters.
 * @default "DIGEST_FORMAT_UNSPECIFIED"
 */
export type V1DigestFormat =
  | "DIGEST_FORMAT_UNSPECIFIED"
  | "DIGEST_FORMAT_JSON"
  | "DIGEST_FORMAT_SLACK"
  | "DIGEST_FORMAT_DISCORD";

/**
 *  - CONNECTION_SCOPE_INSTANCE: Shared by every organization on the instance.
 *  - CONNECTION_SCOPE_ORG: Owned by one organization.
 * @default "CONNECTION_SCOPE_UNSPECIFIED"
 */
export type V1ConnectionScope =
  | "CONNECTION_SCOPE_UNSPECIFIED"
  | "CONNECTION_SCOPE_INSTANCE"
  | "CONNECTION_SCOPE_ORG";

/**
 * A code provider hosts repositories and pull requests: GitHub today, others
 * later. Everything in the API that refers to one carries its kind, so adding
 * a provider adds an enum value and not a parallel set of messages.
 * @default "CODE_PROVIDER_KIND_UNSPECIFIED"
 */
export type V1CodeProviderKind =
  | "CODE_PROVIDER_KIND_UNSPECIFIED"
  | "CODE_PROVIDER_KIND_GITHUB";

/**
 *  - TRIGGER_WEBHOOK: A pull request was opened or updated.
 *  - TRIGGER_MANUAL: Started by a person.
 *  - TRIGGER_COMMENT: Asked for in a comment on the pull request: "/review", or for a
 * follow-up a comment that mentions the reviewer.
 *  - TRIGGER_SCHEDULE: A digest's schedule came round.
 *  - TRIGGER_LABEL: Asked for by putting a label on the pull request.
 * @default "TRIGGER_UNSPECIFIED"
 */
export type RunTrigger =
  | "TRIGGER_UNSPECIFIED"
  | "TRIGGER_WEBHOOK"
  | "TRIGGER_MANUAL"
  | "TRIGGER_RETRY"
  | "TRIGGER_COMMENT"
  | "TRIGGER_SCHEDULE"
  | "TRIGGER_LABEL";

/**
 *  - PHASE_WORKING: The reviewer is writing the change or the next iteration.
 *  - PHASE_CHECKING: Pushed; waiting for the checks and the review of the head commit.
 *  - PHASE_READY: Checks pass and the review found nothing to fix.
 *  - PHASE_STOPPED: The reviewer gave up. phase_detail says why. A comment from a person
 * on the pull request starts it again.
 * @default "PHASE_UNSPECIFIED"
 */
export type OwnedPullRequestPhase =
  | "PHASE_UNSPECIFIED"
  | "PHASE_WORKING"
  | "PHASE_CHECKING"
  | "PHASE_READY"
  | "PHASE_STOPPED";

/**
 *  - AUTH_SCHEME_API_KEY: Sent as an API key (x-api-key). What api.anthropic.com expects.
 *  - AUTH_SCHEME_BEARER: Sent as "Authorization: Bearer". What most gateways expect.
 *  - AUTH_SCHEME_OAUTH_TOKEN: A Claude subscription token, as printed by "claude setup-token". Claude
 * Code signs in with it against the public API, so base_url must be empty.
 * @default "AUTH_SCHEME_UNSPECIFIED"
 */
export type ModelCredentialAuthScheme =
  | "AUTH_SCHEME_UNSPECIFIED"
  | "AUTH_SCHEME_API_KEY"
  | "AUTH_SCHEME_BEARER"
  | "AUTH_SCHEME_OAUTH_TOKEN";

/**
 *  - STATE_WAITING: The pull request it was asked on is not merged yet.
 *  - STATE_WORKING: The pull request is merged and a run is making the change.
 *  - STATE_DONE: A pull request was opened (owned_pull_request_id), or the run found
 * nothing left to do; state_detail says which.
 *  - STATE_FAILED: The run did not finish. state_detail says why; retrying the run takes
 * the follow-up up again.
 *  - STATE_DROPPED: The pull request was closed without being merged, or a person dropped
 * it.
 * @default "STATE_UNSPECIFIED"
 */
export type FollowUpState =
  | "STATE_UNSPECIFIED"
  | "STATE_WAITING"
  | "STATE_WORKING"
  | "STATE_DONE"
  | "STATE_FAILED"
  | "STATE_DROPPED";

/** @default "SEVERITY_UNSPECIFIED" */
export type FindingSeverity =
  | "SEVERITY_UNSPECIFIED"
  | "SEVERITY_INFO"
  | "SEVERITY_WARNING"
  | "SEVERITY_ERROR";

export type AuthServiceApproveCLILoginBody = object;

export interface CodeProviderServiceConnectGitHubAppBody {
  /**
   *  - CONNECTION_SCOPE_INSTANCE: Shared by every organization on the instance.
   *  - CONNECTION_SCOPE_ORG: Owned by one organization.
   */
  scope?: V1ConnectionScope;
  /** The app's ID or its client ID, from the app's settings page. */
  appId?: string;
  /** A private key generated on the app's settings page, in PEM form. */
  privateKey?: string;
  /**
   * OAuth credentials of the app. Used to confirm that whoever installs the
   * app can see the installation, and for GitHub sign-in on the shared app.
   */
  clientId?: string;
  clientSecret?: string;
  /**
   * The secret set on the app's webhook. Empty when the app has no webhook;
   * pull requests then do not trigger reviews.
   */
  webhookSecret?: string;
  /** For GitHub Enterprise Server. Empty means github.com. */
  baseUrl?: string;
}

export interface CodeProviderServiceConnectGitHubUserBody {
  /**
   * A personal access token of the account. It needs to read the
   * repositories and write pull request reviews: for a classic token the
   * "public_repo" scope, or "repo" to include private repositories.
   */
  token?: string;
  /**
   * Who may ask for reviews by comment, as GitHub logins. Empty means only
   * the account itself.
   */
  triggerLogins?: string[];
  /** For GitHub Enterprise Server. Empty means github.com. */
  baseUrl?: string;
  /**
   * How often each repository is polled. 0 means the default, one minute.
   * @format int32
   */
  pollIntervalSeconds?: number;
  /**
   * Labels that ask for a review when one of trigger_logins puts them on a
   * pull request. Empty means labels are not looked at.
   */
  triggerLabels?: string[];
}

export interface CodeProviderServiceImportRepositoryBody {
  /**
   * "owner/name", or any GitHub URL of the repository, such as that of one
   * of its pull requests.
   */
  repository?: string;
}

export interface CodeProviderServiceStartGitHubAppManifestBody {
  /**
   *  - CONNECTION_SCOPE_INSTANCE: Shared by every organization on the instance.
   *  - CONNECTION_SCOPE_ORG: Owned by one organization.
   */
  scope?: V1ConnectionScope;
  /**
   * GitHub organization that should own the app. Empty means the personal
   * account of whoever completes the flow on GitHub.
   */
  githubOwner?: string;
  /**
   * Proposed app name; GitHub lets the user change it. App names are unique
   * across GitHub.
   */
  appName?: string;
  /** For GitHub Enterprise Server. Empty means github.com. */
  baseUrl?: string;
}

export type CodeProviderServiceStartInstallationBody = object;

export type CodeProviderServiceSyncInstallationBody = object;

export interface CodeProviderServiceUpdateGitHubAppBody {
  /** Each of these replaces the stored value when set and keeps it when empty. */
  privateKey?: string;
  clientId?: string;
  clientSecret?: string;
  webhookSecret?: string;
}

export interface CodeProviderServiceUpdateGitHubUserBody {
  /**
   * Replaces the stored token when set and keeps it when empty. It must
   * belong to the same account.
   */
  token?: string;
  /** Replaces the list. Empty means only the account itself. */
  triggerLogins?: string[];
  /**
   * Replaces the polling interval when set and keeps it when 0. Setting it,
   * even to the value it has, also forgets an earlier rate limit: polling
   * goes back to exactly this interval.
   * @format int32
   */
  pollIntervalSeconds?: number;
  /**
   * Replaces the list. Empty means labels are not looked at. A label asks
   * for reviews from when it is set: applied earlier, it does nothing.
   */
  triggerLabels?: string[];
}

/** A field that is not set is left as it is. */
export interface CodeProviderServiceUpdateRepositoryBody {
  enabled?: boolean;
  /** Cannot be turned on for a repository added by hand. */
  autoReview?: boolean;
  followUpIssues?: boolean;
  /** Turning it off forgets the copied issues and pull requests. */
  itemsTracked?: boolean;
}

export interface ConfigServiceCreatePromptBody {
  name?: string;
  instructions?: string;
}

export interface ConfigServiceCreateRuleBody {
  name?: string;
  enabled?: boolean;
  /**
   * Every non-empty list must match for the rule to apply. An empty list
   * matches everything. Patterns are globs: * matches within a path segment,
   * ** matches across segments.
   */
  match?: V1RuleMatch;
  action?: V1RuleAction;
}

export interface ConfigServiceCreateSkillBody {
  name?: string;
  description?: string;
  files?: V1SkillSource[];
}

export interface ConfigServicePreviewReviewBody {
  repositoryId?: string;
  /** @format int32 */
  pullRequestNumber?: number;
}

export interface ConfigServiceReorderRulesBody {
  /** Every rule ID, in the new order. */
  ids?: string[];
}

export interface ConfigServiceUpdatePromptBody {
  /** Empty keeps the current name. */
  name?: string;
  instructions?: string;
}

export interface ConfigServiceUpdateRuleBody {
  name?: string;
  enabled?: boolean;
  /**
   * Every non-empty list must match for the rule to apply. An empty list
   * matches everything. Patterns are globs: * matches within a path segment,
   * ** matches across segments.
   */
  match?: V1RuleMatch;
  action?: V1RuleAction;
}

export interface ConfigServiceUpdateSkillBody {
  description?: string;
  files?: V1SkillSource[];
}

export type DigestServiceRunDigestBody = object;

export interface HarnessProviderServiceCreateModelCredentialBody {
  name?: string;
  /**  - KIND_ANTHROPIC: The Anthropic API, or a gateway that speaks it. */
  kind?: V1ModelCredentialKind;
  baseUrl?: string;
  /**
   *  - AUTH_SCHEME_API_KEY: Sent as an API key (x-api-key). What api.anthropic.com expects.
   *  - AUTH_SCHEME_BEARER: Sent as "Authorization: Bearer". What most gateways expect.
   *  - AUTH_SCHEME_OAUTH_TOKEN: A Claude subscription token, as printed by "claude setup-token". Claude
   * Code signs in with it against the public API, so base_url must be empty.
   */
  authScheme?: ModelCredentialAuthScheme;
  model?: string;
  /** The API key or token. Stored encrypted and never returned. */
  secret?: string;
  isDefault?: boolean;
}

export interface HarnessProviderServiceCreateRunnerBody {
  name?: string;
  labels?: string[];
  /**
   * Defaults to 1.
   * @format int32
   */
  maxParallel?: number;
  deepDive?: boolean;
  modelCredentialId?: string;
}

export type HarnessProviderServiceRegenerateRunnerTokenBody = object;

export interface HarnessProviderServiceUpdateModelCredentialBody {
  name?: string;
  baseUrl?: string;
  /**
   *  - AUTH_SCHEME_API_KEY: Sent as an API key (x-api-key). What api.anthropic.com expects.
   *  - AUTH_SCHEME_BEARER: Sent as "Authorization: Bearer". What most gateways expect.
   *  - AUTH_SCHEME_OAUTH_TOKEN: A Claude subscription token, as printed by "claude setup-token". Claude
   * Code signs in with it against the public API, so base_url must be empty.
   */
  authScheme?: ModelCredentialAuthScheme;
  model?: string;
  /** Empty keeps the stored secret; a value replaces it. */
  secret?: string;
  isDefault?: boolean;
}

export interface HarnessProviderServiceUpdateRunnerBody {
  name?: string;
  labels?: string[];
  /** @format int32 */
  maxParallel?: number;
  /** Replaces the runner's setting, like the other fields. */
  deepDive?: boolean;
  /** Empty clears it. */
  modelCredentialId?: string;
}

export interface OrgServiceAddMemberBody {
  /** Login of the user to add. */
  login?: string;
  role?: V1Role;
}

export interface OrgServiceUpdateMemberBody {
  role?: V1Role;
}

export interface OrgServiceUpdateOrgBody {
  name?: string;
  /**
   * Between 1 and the instance limit.
   * @format int32
   */
  maxConcurrentRuns?: number;
  /**
   * Between 5 minutes and 7 days.
   * @format int32
   */
  queueTimeoutSeconds?: number;
  /**
   * Replaces the list. Empty clears it. Each login has to be an account on
   * the GitHub the organization's connections reach.
   */
  trustedForkLogins?: string[];
}

export type RunServiceCancelRunBody = object;

export interface RunServiceCreateFollowUpBody {
  repositoryId?: string;
  /**
   * The pull request whose merge the follow-up waits for. One that is
   * already merged is taken up at once.
   * @format int32
   */
  pullRequestNumber?: number;
  /** What is to be done, for the reviewer to read when the merge happens. */
  task?: string;
}

export interface RunServiceCreateRunBody {
  repositoryId?: string;
  /** @format int32 */
  pullRequestNumber?: number;
  /**
   * Runners that may take the run. Empty means any runner. The labels of the
   * rule that matches the pull request still apply.
   */
  runnerIds?: string[];
}

export type RunServiceDropFollowUpBody = object;

export type RunServiceReleaseOwnedPullRequestBody = object;

export type RunServiceRetryRunBody = object;

export interface TrackerServiceCreateSavedViewBody {
  page?: V1SavedViewPage;
  name?: string;
  query?: string;
  pinned?: boolean;
}

export interface TrackerServiceSyncItemsBody {
  /** None means every tracked repository. */
  repositoryIds?: string[];
}

/** A field that is not set is left as it is. */
export interface TrackerServiceUpdateSavedViewBody {
  name?: string;
  query?: string;
  pinned?: boolean;
}

export interface GoogleRpcStatus {
  /** @format int32 */
  code?: number;
  message?: string;
  details?: ProtobufAny[];
}

export interface ProtobufAny {
  "@type"?: string;
  [key: string]: any;
}

export interface V1APIToken {
  id?: string;
  name?: string;
  /** @format date-time */
  createdAt?: string;
  /** @format date-time */
  lastUsedAt?: string;
}

export interface V1AdminCount {
  name?: string;
  /** @format int64 */
  count?: string;
}

export interface V1AdminDay {
  /** The day, as YYYY-MM-DD. */
  date?: string;
  /** @format int64 */
  runs?: string;
  /** @format int64 */
  runsFailed?: string;
  /** @format int64 */
  usersNew?: string;
}

export interface V1AdminOrg {
  id?: string;
  slug?: string;
  name?: string;
  personal?: boolean;
  /** @format date-time */
  createdAt?: string;
  /** Logins of the organization's owners. */
  owners?: string[];
  /** @format int64 */
  members?: string;
  /** @format int64 */
  runners?: string;
  /** @format int64 */
  runnersOnline?: string;
  /** @format int64 */
  repositories?: string;
  /** @format int64 */
  repositoriesEnabled?: string;
  /** @format int64 */
  runs?: string;
  /** @format int64 */
  runs30d?: string;
  /** @format date-time */
  lastRunAt?: string;
}

export interface V1AdminOverview {
  /** The server's version. */
  version?: string;
  /** @format int64 */
  users?: string;
  /** @format int64 */
  usersNew7d?: string;
  /** @format int64 */
  usersNew30d?: string;
  /**
   * Users seen in a browser or through an API token in the last 7 days.
   * @format int64
   */
  usersActive7d?: string;
  /** @format int64 */
  orgs?: string;
  /**
   * Organizations other than the personal one each user gets.
   * @format int64
   */
  orgsShared?: string;
  /**
   * Organizations with at least one run in the last 30 days.
   * @format int64
   */
  orgsActive30d?: string;
  /**
   * Runners that registered; one created but never started is not counted.
   * @format int64
   */
  runners?: string;
  /** @format int64 */
  runnersOnline?: string;
  /** @format int64 */
  repositories?: string;
  /**
   * Repositories switched on for review.
   * @format int64
   */
  repositoriesEnabled?: string;
  /** @format int64 */
  repositoriesNew30d?: string;
  /**
   * Code provider connections: GitHub Apps and personal access tokens.
   * @format int64
   */
  connections?: string;
  /** @format int64 */
  digests?: string;
  /** @format int64 */
  runs?: string;
  /** @format int64 */
  runs24h?: string;
  /** @format int64 */
  runs7d?: string;
  /** @format int64 */
  runs30d?: string;
  /** @format int64 */
  runsQueued?: string;
  /** @format int64 */
  runsRunning?: string;
  /** @format int64 */
  runsSucceeded7d?: string;
  /** @format int64 */
  runsFailed7d?: string;
  /** One entry per day of the last 30, oldest first, in UTC. */
  days?: V1AdminDay[];
  /** Runs of the last 30 days by kind: review, follow_up, iteration, digest. */
  runsByKind30d?: V1AdminCount[];
}

export interface V1AdminRepository {
  id?: string;
  fullName?: string;
  htmlUrl?: string;
  /** Slug of the organization the repository was added to. */
  orgSlug?: string;
  private?: boolean;
  enabled?: boolean;
  /** @format date-time */
  createdAt?: string;
  /** @format int64 */
  runs?: string;
  /** @format date-time */
  lastRunAt?: string;
}

export interface V1AdminUser {
  user?: V1User;
  /** Sign-in providers the user has an identity with, such as "github". */
  providers?: string[];
  /** Slugs of the organizations the user is a member of. */
  orgs?: string[];
  /**
   * When a browser session or API token of the user was last used.
   * @format date-time
   */
  lastSeenAt?: string;
}

export interface V1AuthConfig {
  /** Sign-in methods to offer, in display order. Empty when none is configured. */
  identityProviders?: V1IdentityProvider[];
  /** Insecure development login is enabled. Never true in production. */
  devLoginEnabled?: boolean;
}

export interface V1CLILogin {
  userCode?: string;
  machineName?: string;
  approved?: boolean;
  /** @format date-time */
  expiresAt?: string;
}

export interface V1Connection {
  id?: string;
  /**
   * A code provider hosts repositories and pull requests: GitHub today, others
   * later. Everything in the API that refers to one carries its kind, so adding
   * a provider adds an enum value and not a parallel set of messages.
   */
  kind?: V1CodeProviderKind;
  /**
   *  - CONNECTION_SCOPE_INSTANCE: Shared by every organization on the instance.
   *  - CONNECTION_SCOPE_ORG: Owned by one organization.
   */
  scope?: V1ConnectionScope;
  /** Display name. For GitHub, the app's name. */
  name?: string;
  /** Web URL of the provider. https://github.com unless self-hosted. */
  baseUrl?: string;
  /**
   * False when the provider cannot reach this server, so changes are only
   * picked up by a manual sync and pull requests do not trigger reviews.
   */
  webhooksActive?: boolean;
  /** Where the provider sends webhooks for this connection. */
  webhookUrl?: string;
  /** @format date-time */
  createdAt?: string;
  /** Whether the caller may delete this connection. */
  canManage?: boolean;
  github?: V1GitHubApp;
  /** A GitHub account that reviews through a personal access token. */
  githubUser?: V1GitHubUser;
}

export interface V1ConnectionCheck {
  /** True when nothing below needs attention. */
  ok?: boolean;
  permissions?: V1PermissionCheck[];
  events?: V1EventCheck[];
  /** The webhook URL set at the provider. Empty when it has none. */
  webhookUrl?: string;
  /** Whether that is this server's webhook URL. */
  webhookUrlOk?: boolean;
  installations?: V1InstallationCheck[];
  /** Everything that needs attention, as sentences. */
  problems?: string[];
  /** The page at the provider where permissions and events are changed. */
  settingsUrl?: string;
}

export interface V1CreateCLILoginRequest {
  /** Shown to the user on the approval page. */
  machineName?: string;
}

export interface V1CreateCLILoginResponse {
  /** Short code the user confirms in the browser. */
  userCode?: string;
  /** Secret the CLI uses to poll. Never shown to the user. */
  pollToken?: string;
  /** Page to open in the browser. */
  verificationUrl?: string;
  /** @format date-time */
  expiresAt?: string;
}

export interface V1CreateOrgRequest {
  slug?: string;
  name?: string;
}

export interface V1CreateRunnerResponse {
  runner?: V1Runner;
  /** Shown once. Single use. */
  registrationToken?: string;
  /** Ready-to-copy command that starts the runner on a machine. */
  startCommand?: string;
  /**
   * Ready-to-copy command that installs it as a cluster agent instead, which
   * runs each review in a pod of its own.
   */
  agentInstallCommand?: string;
  /**
   * Ready-to-copy command that registers the runner and installs it as a
   * service of the current user (launchd on macOS, systemd on Linux), so it
   * keeps running without a terminal.
   */
  serviceInstallCommand?: string;
  /**
   * Ready-to-copy command that installs the faros binary on the machine,
   * from this server. Empty when the server has no binaries to hand out.
   */
  installCommand?: string;
}

export type V1DeleteAPITokenResponse = object;

export type V1DeleteConnectionResponse = object;

export type V1DeleteDigestResponse = object;

export type V1DeleteInstallationResponse = object;

export type V1DeleteModelCredentialResponse = object;

export type V1DeleteOrgResponse = object;

export type V1DeletePromptResponse = object;

export type V1DeleteRepositoryResponse = object;

export type V1DeleteRuleResponse = object;

export type V1DeleteRunResponse = object;

export type V1DeleteRunnerResponse = object;

export type V1DeleteSavedViewResponse = object;

export type V1DeleteSkillResponse = object;

export interface V1Digest {
  id?: string;
  /** Everything a person sets on a digest. */
  spec?: V1DigestSpec;
  /** The connection's display name and, for a GitHub user, its account. */
  connectionName?: string;
  connectionLogin?: string;
  hasWebhookSecret?: boolean;
  /**
   * Everything before this was read already.
   * @format date-time
   */
  cursorAt?: string;
  /** @format date-time */
  nextDueAt?: string;
  lastRunId?: string;
  /** @format date-time */
  lastSentAt?: string;
  /** Why the last look failed; empty when it worked. */
  lastError?: string;
  /** @format date-time */
  createdAt?: string;
  /** @format date-time */
  updatedAt?: string;
  /**
   * When the digest was last looked at, and what came of it: a run queued,
   * nothing new to say, or the problem.
   * @format date-time
   */
  lookedAt?: string;
  lastOutcome?: string;
}

export interface V1DigestDelivery {
  id?: string;
  runId?: string;
  /** @format int32 */
  attempt?: number;
  /**
   * 0 when the webhook did not answer; error then says why.
   * @format int32
   */
  statusCode?: number;
  response?: string;
  error?: string;
  /** @format date-time */
  sentAt?: string;
}

/** Something a digest said or is reminding about. */
export interface V1DigestItem {
  key?: string;
  /**
   * opened | review_requested | mentioned | assigned | replied | pushed |
   * checks_failed | changes_requested | waiting | stale
   */
  kind?: string;
  repository?: string;
  /** @format int32 */
  number?: number;
  title?: string;
  url?: string;
  /** @format date-time */
  firstSeenAt?: string;
  /** @format date-time */
  lastSentAt?: string;
  /** What the digest last said about it. */
  text?: string;
}

/**
 * A digest's message with what each line is about, for showing it grouped
 * by repository with links.
 */
export interface V1DigestMessage {
  lines?: V1DigestMessageLine[];
  /** One optional sentence about the whole. */
  note?: string;
}

export interface V1DigestMessageLine {
  key?: string;
  /**
   * opened | review_requested | mentioned | assigned | replied | pushed |
   * checks_failed | changes_requested | waiting | stale
   */
  kind?: string;
  /** owner/name */
  repository?: string;
  /** @format int32 */
  number?: number;
  /** True for an issue, false for a pull request. */
  issue?: boolean;
  title?: string;
  url?: string;
  /** The line the reviewer wrote. */
  text?: string;
  /** A reminder said before. */
  repeat?: boolean;
}

/**
 * One repository a digest watches. It always tells about what involves the
 * login there: asked to review, mentioned, assigned, author, or in a thread.
 * The switches add what a maintainer wants to see too.
 */
export interface V1DigestRepository {
  /** owner/name */
  fullName?: string;
  /** Every pull request opened, by anyone. */
  allPullRequests?: boolean;
  /** Every issue opened, by anyone. */
  allIssues?: boolean;
  /**
   * Every pull request nobody has reviewed for the digest's stale period,
   * not only the login's own.
   */
  unreviewedPullRequests?: boolean;
}

/** When a digest looks: an interval, or times of day on weekdays. */
export interface V1DigestSchedule {
  /**
   * Every this many seconds, an hour or more. 0 means times of day instead.
   * @format int32
   */
  intervalSeconds?: number;
  /** "HH:MM", in time_zone. */
  times?: string[];
  /** 0 is Sunday, 6 Saturday. Defaults to Monday to Friday. */
  weekdays?: number[];
  /** An IANA name such as "Europe/Vilnius". Defaults to UTC. */
  timeZone?: string;
}

/** Everything a person sets on a digest. */
export interface V1DigestSpec {
  name?: string;
  /**
   * The connection whose token reads the repositories. A GitHub user
   * connection sees what the person sees, including repositories where no
   * app is installed.
   */
  connectionId?: string;
  /**
   * The GitHub login the digest is about. Empty means the connection's own
   * account, for a GitHub user connection.
   */
  login?: string;
  repositories?: V1DigestRepository[];
  /** The person's instructions for what to tell and how. */
  prompt?: string;
  /** When a digest looks: an interval, or times of day on weekdays. */
  schedule?: V1DigestSchedule;
  /**
   * A pull request nobody reviewed for this long is stale. Default four days.
   * @format int32
   */
  staleAfterSeconds?: number;
  /**
   * How often a state that still holds is said again. Default a day.
   * @format int32
   */
  remindEverySeconds?: number;
  /**
   * Where the message goes. Empty means the digest is only shown here. An
   * incoming-webhook URL is itself a credential, so members who may not edit
   * the digest read back only its scheme and host; admins the whole URL.
   */
  webhookUrl?: string;
  /**
   * Signs the request body (X-Faros-Signature-256). Write-only; empty on
   * update keeps the stored one.
   */
  webhookSecret?: string;
  /**
   * How the message is sent to the webhook.
   *
   *  - DIGEST_FORMAT_JSON: A JSON document with the items, signed with the secret.
   *  - DIGEST_FORMAT_SLACK: The shape Slack and Mattermost incoming webhooks take: {"text": ...}.
   *  - DIGEST_FORMAT_DISCORD: The shape Discord webhooks take: {"content": ...}, at most 2000
   * characters.
   */
  format?: V1DigestFormat;
  enabled?: boolean;
}

export type V1DropFollowUpResponse = object;

export interface V1EventCheck {
  name?: string;
  subscribed?: boolean;
  /** What stops working without it. */
  purpose?: string;
}

/**
 * Something the reviewer was asked to do once a pull request is merged
 * ("once this merges, open a follow-up PR that ..."). When the merge happens
 * the reviewer makes the change on the base branch and opens a pull request
 * from it, which becomes an OwnedPullRequest.
 */
export interface V1FollowUp {
  id?: string;
  repositoryId?: string;
  /** owner/name */
  repository?: string;
  /**
   * The pull request it was asked on, whose merge it waits for.
   * @format int32
   */
  pullRequestNumber?: number;
  pullRequestTitle?: string;
  pullRequestUrl?: string;
  /** Who asked, and what is to be done, in the reviewer's words. */
  askedBy?: string;
  task?: string;
  /**
   *  - STATE_WAITING: The pull request it was asked on is not merged yet.
   *  - STATE_WORKING: The pull request is merged and a run is making the change.
   *  - STATE_DONE: A pull request was opened (owned_pull_request_id), or the run found
   * nothing left to do; state_detail says which.
   *  - STATE_FAILED: The run did not finish. state_detail says why; retrying the run takes
   * the follow-up up again.
   *  - STATE_DROPPED: The pull request was closed without being merged, or a person dropped
   * it.
   */
  state?: FollowUpState;
  stateDetail?: string;
  /** The follow-up run that recorded it, and the run that does it. */
  askedRunId?: string;
  runId?: string;
  /** The pull request the run opened, once it has. */
  ownedPullRequestId?: string;
  /** @format date-time */
  createdAt?: string;
  /** @format date-time */
  updatedAt?: string;
  /**
   * The issue that tracks it in the repository, when the repository has
   * follow_up_issues on; 0 while there is none.
   * @format int32
   */
  issueNumber?: number;
  issueUrl?: string;
  /** Why there is no issue, when one was wanted and could not be opened. */
  issueNote?: string;
  /**
   * The branch a backport brings the pull request's change to, once it is
   * merged; empty for any other follow-up.
   */
  backportTo?: string;
}

export interface V1GitHubApp {
  appId?: string;
  slug?: string;
  /** The app's settings page on GitHub. */
  htmlUrl?: string;
  /** Account that owns the app. */
  ownerLogin?: string;
}

export interface V1GitHubAppRequirements {
  /**
   * "Callback URL". "Request user authorization (OAuth) during installation"
   * must be switched on as well.
   */
  callbackUrl?: string;
  /** "Webhook URL". Empty when this server cannot be reached by the provider. */
  webhookUrl?: string;
  permissions?: V1PermissionCheck[];
  events?: V1EventCheck[];
  /** Additional callback URL, needed only for signing in with the shared app. */
  signInCallbackUrl?: string;
}

/** A GitHub account that reviews through a personal access token. */
export interface V1GitHubUser {
  login?: string;
  /** The account's profile on GitHub. */
  htmlUrl?: string;
  /**
   * GitHub logins whose review commands are acted on: a comment on a pull
   * request that starts with "/review", or with "@<login> review" naming this
   * account. Anyone else's are ignored.
   */
  triggerLogins?: string[];
  /**
   * How often each of the account's repositories is asked for new comments,
   * as chosen for this connection. Every repository with new comments costs
   * one request against the token's rate limit per poll; an unchanged one
   * costs none.
   * @format int32
   */
  pollIntervalSeconds?: number;
  /**
   * The interval in force. Longer than poll_interval_seconds when GitHub
   * rate limited the token and the server slowed down by itself: it doubles
   * the interval each time, so this is the first value that held. Setting
   * poll_interval_seconds to it makes the choice the connection's own.
   * @format int32
   */
  effectivePollIntervalSeconds?: number;
  /**
   * When GitHub last rate limited the token. Unset when it never did since
   * the interval was last set.
   * @format date-time
   */
  rateLimitedAt?: string;
  /**
   * Set while polling is stopped because GitHub said when the limit lifts.
   * @format date-time
   */
  pollingPausedUntil?: string;
  /**
   * The shortest and longest interval that can be set.
   * @format int32
   */
  minPollIntervalSeconds?: number;
  /** @format int32 */
  maxPollIntervalSeconds?: number;
  /**
   * Labels that ask for a review when one of trigger_logins puts them on a
   * pull request. Each time the label is applied asks for one review. Empty
   * when labels are not looked at.
   */
  triggerLabels?: string[];
}

/**
 * A way to sign in: a code provider such as GitHub, or a generic OpenID
 * Connect issuer.
 */
export interface V1IdentityProvider {
  /** Stable identifier, also the path segment of its sign-in URL. Examples: "github", "oidc". */
  id?: string;
  /** Set when signing in goes through a code provider. Unspecified for generic single sign-on. */
  codeProviderKind?: V1CodeProviderKind;
  /** Name to show on the sign-in button. Examples: "GitHub", "Dex". */
  displayName?: string;
  /** Path to send the browser to. Accepts a `redirect` query parameter. */
  loginPath?: string;
}

export interface V1Installation {
  id?: string;
  connectionId?: string;
  /**
   * A code provider hosts repositories and pull requests: GitHub today, others
   * later. Everything in the API that refers to one carries its kind, so adding
   * a provider adds an enum value and not a parallel set of messages.
   */
  kind?: V1CodeProviderKind;
  /** The provider's own ID for the installation. */
  externalId?: string;
  /** Account the integration is installed on, such as a GitHub user or organization. */
  accountName?: string;
  /** "User" or "Organization" on GitHub. */
  accountType?: string;
  accountAvatarUrl?: string;
  /** Page at the provider where repository access is changed. */
  htmlUrl?: string;
  /**
   * True when the installation covers every repository of the account,
   * including future ones.
   */
  allRepositories?: boolean;
  suspended?: boolean;
  /** @format int32 */
  repositoryCount?: number;
  /** @format date-time */
  createdAt?: string;
  /**
   * True for the stand-in installation of a GitHub user connection: its
   * repositories are added with ImportRepository and it cannot be synced.
   */
  manual?: boolean;
}

/**
 * An installation can lag behind its app: when an app asks for more, each
 * account has to accept before the installation gets it.
 */
export interface V1InstallationCheck {
  installationId?: string;
  accountName?: string;
  permissions?: V1PermissionCheck[];
  ok?: boolean;
  /** Set when the installation could not be read from the provider. */
  error?: string;
  /** Where the account's owner reviews and accepts permissions. */
  htmlUrl?: string;
}

/**
 * An issue or a pull request. Fields from requested_reviewers on are for pull
 * requests only.
 */
export interface V1Item {
  id?: string;
  repositoryId?: string;
  /** owner/name */
  repository?: string;
  kind?: V1ItemKind;
  /** @format int32 */
  number?: number;
  title?: string;
  htmlUrl?: string;
  /**  - ITEM_STATE_MERGED: Pull requests only. */
  state?: V1ItemState;
  /** Why an issue closed: COMPLETED or NOT_PLANNED. */
  stateReason?: string;
  draft?: boolean;
  author?: string;
  assignees?: string[];
  labels?: V1ItemLabel[];
  milestone?: string;
  /** @format int32 */
  comments?: number;
  /** @format date-time */
  createdAt?: string;
  /** @format date-time */
  updatedAt?: string;
  /** @format date-time */
  closedAt?: string;
  /** @format date-time */
  mergedAt?: string;
  requestedReviewers?: string[];
  /** Team slugs. */
  requestedTeams?: string[];
  /** The latest review of each person. */
  reviews?: V1ItemReview[];
  /**
   * GitHub's own summary under branch protection: APPROVED,
   * CHANGES_REQUESTED, REVIEW_REQUIRED, or empty.
   */
  reviewDecision?: string;
  /**
   * Where an open pull request stands, from its reviews and its labels
   * together. Repositories run by Prow say "approved" with the lgtm and approved
   * labels rather than with GitHub reviews, so both count.
   *
   *  - REVIEW_STATE_DRAFT: A draft, or labelled do-not-merge/work-in-progress.
   *  - REVIEW_STATE_BLOCKED: Held: another do-not-merge/ label, or needs-rebase.
   *  - REVIEW_STATE_CHANGES_REQUESTED: Someone's latest review asks for changes.
   *  - REVIEW_STATE_NEEDS_REVIEW: Nobody approved yet.
   *  - REVIEW_STATE_APPROVED: Approved by someone, but not yet everything merging takes.
   *  - REVIEW_STATE_READY: Approved as merging requires (lgtm and approved, or GitHub's review
   * decision), and no check is failing.
   */
  reviewState?: V1ReviewState;
  /** The head commit's checks: SUCCESS, FAILURE, ERROR, PENDING, EXPECTED, or empty. */
  checks?: string;
  /** MERGEABLE, CONFLICTING or UNKNOWN. */
  mergeable?: string;
  /** @format int32 */
  additions?: number;
  /** @format int32 */
  deletions?: number;
  headRef?: string;
  baseRef?: string;
}

export interface V1ItemLabel {
  name?: string;
  /** Hex without "#", as GitHub has it. */
  color?: string;
}

export interface V1ItemReview {
  login?: string;
  /** APPROVED, CHANGES_REQUESTED or COMMENTED. */
  state?: string;
  /** @format date-time */
  submittedAt?: string;
}

export interface V1ListAPITokensResponse {
  tokens?: V1APIToken[];
}

export interface V1ListAdminOrgsResponse {
  orgs?: V1AdminOrg[];
  truncated?: boolean;
}

export interface V1ListAdminRepositoriesResponse {
  repositories?: V1AdminRepository[];
  truncated?: boolean;
}

export interface V1ListAdminUsersResponse {
  users?: V1AdminUser[];
  /** The list was cut at the server's limit; the overview has the total. */
  truncated?: boolean;
}

export interface V1ListConnectionsResponse {
  connections?: V1Connection[];
  /**
   * What an existing GitHub App must be set to before it is connected by its
   * credentials: the values to enter on its settings page.
   */
  githubRequirements?: V1GitHubAppRequirements;
  /** Whether the caller may create an instance-wide connection. */
  canCreateInstanceConnection?: boolean;
  /** Whether the caller may create a connection owned by this organization. */
  canCreateOrgConnection?: boolean;
}

export interface V1ListDigestDeliveriesResponse {
  deliveries?: V1DigestDelivery[];
}

export interface V1ListDigestItemsResponse {
  items?: V1DigestItem[];
}

export interface V1ListDigestsResponse {
  digests?: V1Digest[];
}

export interface V1ListFollowUpsResponse {
  followUps?: V1FollowUp[];
}

export interface V1ListInstallationsResponse {
  installations?: V1Installation[];
}

export interface V1ListItemsResponse {
  /** Most recently updated first. */
  items?: V1Item[];
  /**
   * True when there were more than the server hands over at once; the least
   * recently updated ones were left out.
   */
  truncated?: boolean;
  repositories?: V1TrackedRepository[];
  /** The caller's logins at the code provider, for filters that say "me". */
  viewerLogins?: string[];
}

export interface V1ListMembersResponse {
  members?: V1Member[];
}

export interface V1ListModelCredentialsResponse {
  credentials?: V1ModelCredential[];
}

export interface V1ListOrgsResponse {
  orgs?: V1Org[];
}

export interface V1ListOwnedPullRequestsResponse {
  pullRequests?: V1OwnedPullRequest[];
}

export interface V1ListPromptsResponse {
  prompts?: V1Prompt[];
  /**
   * The built-in instructions, used when no rule names a prompt. Useful as a
   * starting point for a new one.
   */
  defaultInstructions?: string;
}

export interface V1ListRepositoriesResponse {
  repositories?: V1Repository[];
}

export interface V1ListRulesResponse {
  rules?: V1Rule[];
}

export interface V1ListRunLogResponse {
  entries?: V1RunLogEntry[];
}

export interface V1ListRunnersResponse {
  runners?: V1Runner[];
  /** The version of the server, which is the version /install.sh installs. */
  serverVersion?: string;
  /**
   * Ready-to-copy command that upgrades faros on a runner's machine and
   * restarts the runner service there. Empty when the server has no
   * binaries to hand out.
   */
  upgradeCommand?: string;
}

export interface V1ListRunsResponse {
  runs?: V1Run[];
}

export interface V1ListSavedViewsResponse {
  views?: V1SavedView[];
}

export interface V1ListSkillsResponse {
  skills?: V1Skill[];
}

export interface V1ListWebhookDeliveriesResponse {
  deliveries?: V1WebhookDelivery[];
}

export type V1LogoutRequest = object;

export type V1LogoutResponse = object;

export interface V1Member {
  user?: V1User;
  role?: V1Role;
  /** @format date-time */
  joinedAt?: string;
}

/**
 * Where a harness gets its model from when the organization does not want to
 * rely on whatever each runner machine is logged in to: an API endpoint and a
 * secret. The secret is write-only: it can be set and replaced, never read.
 *
 * A credential is sent to the organization's own runners for the duration of a
 * review. It is not used by the server itself.
 */
export interface V1ModelCredential {
  id?: string;
  name?: string;
  /**  - KIND_ANTHROPIC: The Anthropic API, or a gateway that speaks it. */
  kind?: V1ModelCredentialKind;
  /** Endpoint the harness talks to. Empty means the provider's public API. */
  baseUrl?: string;
  /**
   *  - AUTH_SCHEME_API_KEY: Sent as an API key (x-api-key). What api.anthropic.com expects.
   *  - AUTH_SCHEME_BEARER: Sent as "Authorization: Bearer". What most gateways expect.
   *  - AUTH_SCHEME_OAUTH_TOKEN: A Claude subscription token, as printed by "claude setup-token". Claude
   * Code signs in with it against the public API, so base_url must be empty.
   */
  authScheme?: ModelCredentialAuthScheme;
  /** Model the harness should use. Empty leaves the harness's default. */
  model?: string;
  /** Last four characters of the secret, to tell credentials apart. */
  secretHint?: string;
  /** The default is used by every review whose rule and runner name no credential. */
  isDefault?: boolean;
  /** @format date-time */
  createdAt?: string;
  /** @format date-time */
  updatedAt?: string;
  /**
   * When a review last used it.
   * @format date-time
   */
  lastUsedAt?: string;
  /**
   * Number of rules that name this credential.
   * @format int32
   */
  ruleCount?: number;
  /**
   * Number of runners that name this credential.
   * @format int32
   */
  runnerCount?: number;
}

export interface V1Org {
  id?: string;
  /** URL-safe unique name. */
  slug?: string;
  name?: string;
  /** True for the org created automatically at first sign-in. */
  personal?: boolean;
  /** The signed-in user's role in this org. */
  role?: V1Role;
  /**
   * How many reviews run at once across all of the organization's runners.
   * @format int32
   */
  maxConcurrentRuns?: number;
  /** @format date-time */
  createdAt?: string;
  /**
   * How long a review may wait for a runner before it is given up, in seconds.
   * @format int32
   */
  queueTimeoutSeconds?: number;
  /**
   * Largest max_concurrent_runs this instance allows.
   * @format int32
   */
  maxConcurrentRunsLimit?: number;
  /**
   * GitHub logins whose pull requests from forks are reviewed automatically,
   * in every repository of the organization, as pull requests from the
   * repository itself are. Anyone else's fork is reviewed only when a member
   * asks, since its code runs on the organization's runners. The accounts are
   * looked up when the list is saved and matched by their number afterwards,
   * so a renamed or reassigned login does not carry the trust with it.
   */
  trustedForkLogins?: string[];
}

/**
 * A pull request the reviewer opened because someone asked it to. The
 * reviewer keeps working on it until its checks pass and its own review finds
 * nothing, or until it gives up.
 */
export interface V1OwnedPullRequest {
  id?: string;
  repositoryId?: string;
  /** owner/name */
  repository?: string;
  /** @format int32 */
  number?: number;
  title?: string;
  url?: string;
  /** The branch the reviewer pushes to, and the branch it is to be merged into. */
  branch?: string;
  baseBranch?: string;
  headSha?: string;
  /**
   * The pull request it was asked for on, and who asked.
   * @format int32
   */
  sourcePullRequestNumber?: number;
  requestedBy?: string;
  /**
   *  - PHASE_WORKING: The reviewer is writing the change or the next iteration.
   *  - PHASE_CHECKING: Pushed; waiting for the checks and the review of the head commit.
   *  - PHASE_READY: Checks pass and the review found nothing to fix.
   *  - PHASE_STOPPED: The reviewer gave up. phase_detail says why. A comment from a person
   * on the pull request starts it again.
   */
  phase?: OwnedPullRequestPhase;
  phaseDetail?: string;
  /**
   * Automatic iterations since a person last said something, and how many
   * are made before giving up.
   * @format int32
   */
  attempts?: number;
  /** @format int32 */
  maxAttempts?: number;
  /** The latest run that worked on it. */
  lastRunId?: string;
  /** @format date-time */
  createdAt?: string;
  /** @format date-time */
  updatedAt?: string;
}

/** One permission reviews need, against what is granted. */
export interface V1PermissionCheck {
  /** The provider's name for it, such as "pull_requests". */
  name?: string;
  /** "read" or "write". */
  required?: string;
  /** "read", "write", "admin", or empty when not granted at all. */
  granted?: string;
  ok?: boolean;
  /** What stops working without it. */
  purpose?: string;
}

export interface V1PollCLILoginRequest {
  pollToken?: string;
}

export interface V1PollCLILoginResponse {
  status?: V1PollCLILoginResponseStatus;
  /** Set once, when status first becomes APPROVED. */
  apiToken?: string;
  user?: V1User;
}

export interface V1PreviewReviewResponse {
  /** True when a review would start for this pull request on its next update. */
  wouldReview?: boolean;
  /** Why not, when would_review is false. */
  skipReason?: string;
  /** Name of the rule that decided. Empty when no rule matched and the built-in behaviour applies. */
  ruleName?: string;
  promptName?: string;
  skillNames?: string[];
  runnerLabels?: string[];
  harness?: string;
  /**
   * Whether the repository's base branch has a .faros/review.md, whose
   * content is appended to the instructions.
   */
  repositoryInstructions?: boolean;
  /** The complete prompt the harness would receive. */
  prompt?: string;
  /** Model credential the review would use. Empty means the runner's own login. */
  modelCredentialName?: string;
}

/**
 * Review instructions. They say what to look for; how the harness reads the
 * diff and how it must answer are fixed by the server and cannot be changed
 * from a prompt.
 */
export interface V1Prompt {
  id?: string;
  name?: string;
  instructions?: string;
  /**
   * Starts at 1 and increases with every saved change.
   * @format int32
   */
  version?: number;
  /** @format date-time */
  updatedAt?: string;
  /**
   * Number of rules using this prompt.
   * @format int32
   */
  ruleCount?: number;
}

export type V1ReleaseOwnedPullRequestResponse = object;

export type V1RemoveMemberResponse = object;

export interface V1Repository {
  id?: string;
  installationId?: string;
  /**
   * A code provider hosts repositories and pull requests: GitHub today, others
   * later. Everything in the API that refers to one carries its kind, so adding
   * a provider adds an enum value and not a parallel set of messages.
   */
  kind?: V1CodeProviderKind;
  externalId?: string;
  /** owner/name */
  fullName?: string;
  defaultBranch?: string;
  private?: boolean;
  htmlUrl?: string;
  /**
   * Whether pull requests in this repository are reviewed. For a repository
   * added by hand: whether its comments are polled for review commands.
   */
  enabled?: boolean;
  /** True when it was added with ImportRepository. */
  manual?: boolean;
  /**
   * When a repository added by hand was last polled. Unset before the first time.
   * @format date-time
   */
  polledAt?: string;
  /** Why the last poll failed. Empty when it worked. */
  pollError?: string;
  /**
   * Whether a pull request is reviewed on its own when it is opened or
   * updated. Off means only when asked: a review command in a comment, or a
   * review started by hand. Always false for a repository added by hand, which
   * has no webhooks to hear about pull requests.
   */
  autoReview?: boolean;
  /**
   * Whether a follow-up asked for on a pull request, and waiting for its
   * merge, is tracked as an issue in this repository: opened by the reviewer
   * when the follow-up is recorded, closed when it is done or dropped. Off by
   * default.
   */
  followUpIssues?: boolean;
  /**
   * Whether the repository's issues and pull requests are copied, to be
   * filtered on the Issues and Pull requests pages (TrackerService). On by
   * default for a repository that is reviewed.
   */
  itemsTracked?: boolean;
  /**
   * When the copy was last read. Unset before the first time.
   * @format date-time
   */
  itemsSyncedAt?: string;
  /** Why the last read failed. Empty when it worked. */
  itemsSyncError?: string;
  /**
   * How many open issues and pull requests the copy holds.
   * @format int32
   */
  openIssues?: number;
  /** @format int32 */
  openPullRequests?: number;
}

export interface V1Rule {
  id?: string;
  name?: string;
  enabled?: boolean;
  /**
   * 1 is tried first.
   * @format int32
   */
  position?: number;
  /**
   * Every non-empty list must match for the rule to apply. An empty list
   * matches everything. Patterns are globs: * matches within a path segment,
   * ** matches across segments.
   */
  match?: V1RuleMatch;
  action?: V1RuleAction;
  /** @format date-time */
  updatedAt?: string;
}

export interface V1RuleAction {
  /** Do not review matching pull requests. The other fields are then unused. */
  skip?: boolean;
  /** Prompt to use. Empty means the built-in instructions. */
  promptId?: string;
  skillIds?: string[];
  /** Review draft pull requests too. By default drafts wait until marked ready. */
  reviewDrafts?: boolean;
  /** Only runners that have all of these labels take the review. */
  runnerLabels?: string[];
  /** Harness to run. Empty means claude-code, currently the only one. */
  harness?: string;
  /**
   * Model credential the harness uses. Empty means the organization's default
   * credential, or the runner's own login when there is no default.
   */
  modelCredentialId?: string;
}

/**
 * Every non-empty list must match for the rule to apply. An empty list
 * matches everything. Patterns are globs: * matches within a path segment,
 * ** matches across segments.
 */
export interface V1RuleMatch {
  /** owner/name patterns, such as acme/api or acme/*. */
  repositories?: string[];
  /** Target branch patterns, such as main or release/*. */
  baseBranches?: string[];
  /**
   * The rule applies when at least one changed file matches one of these,
   * such as src/** or **\/*.go.
   */
  paths?: string[];
}

export interface V1Run {
  id?: string;
  repositoryId?: string;
  /** owner/name */
  repository?: string;
  /** @format int32 */
  pullRequestNumber?: number;
  pullRequestTitle?: string;
  pullRequestUrl?: string;
  headSha?: string;
  baseSha?: string;
  /**
   *  - TRIGGER_WEBHOOK: A pull request was opened or updated.
   *  - TRIGGER_MANUAL: Started by a person.
   *  - TRIGGER_COMMENT: Asked for in a comment on the pull request: "/review", or for a
   * follow-up a comment that mentions the reviewer.
   *  - TRIGGER_SCHEDULE: A digest's schedule came round.
   *  - TRIGGER_LABEL: Asked for by putting a label on the pull request.
   */
  trigger?: RunTrigger;
  /**
   *  - STATUS_QUEUED: Waiting for a runner. status_detail says why.
   *  - STATUS_SUCCEEDED: The review was posted.
   *  - STATUS_FAILED: The review could not be produced or posted. status_detail says why.
   *  - STATUS_CANCELLED: Stopped by a person.
   *  - STATUS_SUPERSEDED: Replaced by a run for a newer commit of the same pull request.
   */
  status?: V1RunStatus;
  /** Why the run is waiting, or why it failed. */
  statusDetail?: string;
  /** Name of the runner that took the run. Empty while queued. */
  runnerName?: string;
  /** claude-code | codex | opencode */
  harness?: string;
  /** The reviewer's overall summary. For a follow-up, the answer it posted. */
  summary?: string;
  /** @format int32 */
  findingCount?: number;
  /** Set by GetRun only. */
  findings?: V1RunFinding[];
  /**
   * Link to the posted review at the code provider. For a follow-up, to the
   * posted answer.
   */
  reviewUrl?: string;
  /** @format date-time */
  createdAt?: string;
  /** @format date-time */
  startedAt?: string;
  /** @format date-time */
  finishedAt?: string;
  /** Name of the rule that decided how to review. Empty for the built-in behaviour. */
  ruleName?: string;
  /** Name and version of the prompt used. Empty name means the built-in instructions. */
  promptName?: string;
  /** @format int32 */
  promptVersion?: number;
  skillNames?: string[];
  /** Labels a runner needed to take this run. */
  runnerLabels?: string[];
  /** Model credential the run used. Empty means the runner's own login. */
  modelCredentialName?: string;
  /**
   *  - KIND_REVIEW: A review of the pull request.
   *  - KIND_FOLLOW_UP: The reviewer's answer to something said to it on a pull request: a
   * reply in the thread of one of its comments, or a comment on the
   * conversation, either mentioning it. It has no findings: summary holds
   * the answer and review_url links
   * to it. When the answer was to open a pull request, that pull request
   * is owned_pull_request_id.
   *  - KIND_ITERATION: Work on a pull request the reviewer opened: fixing failed checks,
   * findings of its own review, or what people asked for there.
   *  - KIND_DIGEST: A digest's message: what needs a person in the repositories a digest
   * watches. It has no repository, no commit and no findings: summary
   * holds the message and digest_id names the digest.
   */
  kind?: V1RunKind;
  /** The pull request of the reviewer's own this run opened or worked on. */
  ownedPullRequestId?: string;
  /**
   * Names of the runners picked for this run when it was started by hand.
   * Empty means any runner may take it.
   */
  pickedRunnerNames?: string[];
  /** The digest a KIND_DIGEST run is for, and its name. */
  digestId?: string;
  digestName?: string;
  /**
   * The message a digest run wrote, line by line. Set by GetRun only; summary
   * carries the same message as plain text.
   */
  digestMessage?: V1DigestMessage;
  /**
   * The branch a backport run brings the pull request's change to; empty
   * for any other run.
   */
  backportTo?: string;
}

export interface V1RunDigestResponse {
  /**
   * Unset: the look runs in the background and its run, if any, shows up
   * under the digest and on the Runs page.
   */
  run?: V1Run;
  /** What was started. */
  message?: string;
}

export interface V1RunFinding {
  path?: string;
  /** @format int32 */
  startLine?: number;
  /** @format int32 */
  endLine?: number;
  severity?: FindingSeverity;
  body?: string;
  suggestion?: string;
  /**
   * True when posted as a comment on the line. False when the line is not
   * part of the pull request's diff, in which case the finding is listed in
   * the review summary instead.
   */
  inline?: boolean;
}

export interface V1RunLogEntry {
  /** @format int64 */
  seq?: string;
  /** phase | log | tool | error */
  kind?: string;
  text?: string;
  /** @format date-time */
  createdAt?: string;
}

export interface V1Runner {
  id?: string;
  name?: string;
  labels?: string[];
  /**
   * How many runs this runner takes at once. 1 means single-threaded.
   * @format int32
   */
  maxParallel?: number;
  /**
   *  - STATUS_PENDING: Created, not yet registered.
   *  - STATUS_ONLINE: Registered and connected.
   *  - STATUS_OFFLINE: Registered, not connected.
   */
  status?: V1RunnerStatus;
  /** Reported by the runner. */
  hostname?: string;
  /** Harnesses found on the runner, such as claude-code or codex. */
  harnesses?: string[];
  version?: string;
  /** @format date-time */
  lastSeenAt?: string;
  /** @format date-time */
  createdAt?: string;
  /**
   * When the unused registration token stops working. Unset once registered.
   * @format date-time
   */
  registrationExpiresAt?: string;
  /** The runner reports a version older than the server's. */
  upgradeAvailable?: boolean;
  /**
   * Lets the reviewer run commands in the checkout, inside a sandbox: build
   * the project, run its tests, write throwaway tests to confirm a suspicion.
   * Off means the reviewer only reads the code. This runs the pull request's
   * code on the runner's machine.
   */
  deepDive?: boolean;
  /**
   * The model credential this runner's reviews run on, unless the rule that
   * decides a review names another. Empty means the organization's default,
   * or the runner's own login when there is none.
   */
  modelCredentialId?: string;
  /**
   * Runs in progress on this runner right now, out of max_parallel.
   * @format int32
   */
  activeRuns?: number;
}

export interface V1SavedView {
  id?: string;
  page?: V1SavedViewPage;
  name?: string;
  /** The page's URL query string, without "?". */
  query?: string;
  /** Shown in the navigation. */
  pinned?: boolean;
  /** @format date-time */
  createdAt?: string;
}

/**
 * Reference material the harness can read during a review: coding standards,
 * architecture notes, checklists. The main file is SKILL.md.
 */
export interface V1Skill {
  id?: string;
  name?: string;
  /** One line on when the reviewer should consult this skill. */
  description?: string;
  /** Set by GetSkill, CreateSkill and UpdateSkill; empty in lists. */
  files?: V1SkillSource[];
  /** @format int32 */
  fileCount?: number;
  /** @format int32 */
  totalBytes?: number;
  /** @format int32 */
  version?: number;
  /** @format date-time */
  updatedAt?: string;
  /** @format int32 */
  ruleCount?: number;
}

export interface V1SkillSource {
  /** Relative path inside the skill, such as SKILL.md or docs/errors.md. */
  path?: string;
  /** UTF-8 text. */
  content?: string;
}

export interface V1StartGitHubAppManifestResponse {
  /** URL to POST the form to. */
  actionUrl?: string;
  /** Value of the form field named "manifest". */
  manifest?: string;
}

export interface V1StartInstallationResponse {
  /** Send the browser here. */
  url?: string;
}

export type V1SyncItemsResponse = object;

/** A tracked repository, and how fresh its copy is. */
export interface V1TrackedRepository {
  id?: string;
  fullName?: string;
  htmlUrl?: string;
  /**
   * When it was last read. Unset before the first time.
   * @format date-time
   */
  syncedAt?: string;
  /** Why the last read failed. Empty when it worked. */
  syncError?: string;
}

export interface V1User {
  id?: string;
  login?: string;
  name?: string;
  email?: string;
  avatarUrl?: string;
  /**
   * The user may set up the GitHub App shared by the instance: the first
   * user to sign in, and the server's --admin-users.
   */
  instanceAdmin?: boolean;
  /** @format date-time */
  createdAt?: string;
  /**
   * The user may see the instance-wide admin pages; see AdminService. Set
   * only on the signed-in user, by the server's --admin-users.
   */
  platformAdmin?: boolean;
}

export interface V1WebhookDelivery {
  id?: string;
  connectionId?: string;
  /**
   * A code provider hosts repositories and pull requests: GitHub today, others
   * later. Everything in the API that refers to one carries its kind, so adding
   * a provider adds an enum value and not a parallel set of messages.
   */
  kind?: V1CodeProviderKind;
  /** Event name as the provider calls it, such as "pull_request". */
  event?: string;
  /** Sub-type of the event, such as "opened". May be empty. */
  action?: string;
  /** owner/name when the event concerns a repository. */
  repository?: string;
  /**
   *  - STATUS_PROCESSED: Acted on.
   *  - STATUS_IGNORED: Valid, but nothing to do for this event.
   */
  status?: V1WebhookDeliveryStatus;
  /** What was done, or why nothing was. */
  detail?: string;
  /** @format date-time */
  receivedAt?: string;
}
