# faros design

Status: draft, 2026-11-23

faros is a code review bot where the reviewer is a coding harness (Claude Code,
Codex, OpenCode) running against a real checkout of the pull request. It connects
to GitHub through a GitHub App, and runs the harness either on a machine you own
or in a pod in a cluster you own, using your own model.

It is offered as a hosted service and as the same software self-hosted.

## Goals

- The shortest path from "I have a repo and a model" to a free review on a PR.
- Multi-tenant: every user gets an organization and can invite others.
- The harness is the only thing that reviews code. The control plane never calls
  a model itself.
- Three ways to bring a harness, in increasing order of trust placed in the
  service: a runner on your device, an agent in your cluster, or model
  credentials handed to the service, which then runs the harness for you.
- The control plane never holds a tenant's cluster credentials. It holds model
  credentials only for orgs that choose the managed provider.
- Rules, prompts and skills are configurable per org and per repo.

## Non-goals for v1

- Agents that push commits or open PRs. v1 is review-only.
- GitLab, Bitbucket and other forges.
- Paying for tenants' model usage. The service may supply compute, never
  tokens.

## Prior art

No open source project covers this combination. Worth reading before building:

| Project | Borrow |
|---|---|
| [Kelos](https://github.com/kelos-dev/kelos) | Running harnesses in ephemeral pods from GitHub webhooks |
| [bugbot](https://github.com/ccyrene/bugbot) | Webhook server that shells out to a CLI harness on a checkout |
| [Kodus](https://github.com/kodustech/kodus-ai), [PR-Agent](https://github.com/The-PR-Agent/pr-agent) | Rule model and GitHub review UX |
| [Open SWE](https://github.com/langchain-ai/open-swe) | Pluggable sandbox-provider interface |
| [agent-sandbox](https://github.com/kubernetes-sigs/agent-sandbox) | Sandbox CRD and warm pools for the pod provider |

## Architecture

```
Code provider ─webhooks─▶ ┌──────────────── control plane ─────────────────┐
(instance + org-owned)    │ webhook ingest (per-app URL and secret)        │
            ◀─reviews──── │ gRPC API + grpc-gateway (REST for UI and CLI)  │
                          │ Postgres: state and job queue                  │
                          │ dispatcher → HarnessProvider                   │
                          └────┬──────────────────┬──────────────────┬─────┘
                               │ reverse-dialed tunnels              │ creates Job
                     runner on a device   cluster agent in      sandboxed pod in the
                     (tunnel provider)    tenant cluster        service's cluster
                                          (agent provider)      (managed provider)
                                               │ creates Job         │
                                          runner in pod         runner in pod ──▶ model proxy
                                                                (no model key)    (adds org's key)
```

Components, all built from one Go module:

- `faros server`: API, webhook ingest, dispatcher, embedded UI, migrations.
- `faros runner`: checks out the PR, runs the harness, streams results.
- `faros agent`: runs in a tenant cluster and creates a Job per run.
- `faros` CLI: login, org and runner management.

- `faros proxy`: model proxy used by the managed provider.

Everything outside the control plane dials out to it. Nothing needs an inbound
port, and the control plane stores no kubeconfigs.

## Tenancy

- Login is GitHub OAuth through the instance GitHub App.
- First login creates a personal org with the user as owner. Users can create
  more orgs and invite others by GitHub login or email.
- Org roles: `owner` (members, quotas, GitHub apps), `admin` (runners,
  providers, rules, prompts, skills), `member` (view runs, trigger reviews).
- Instance roles: `instance_admin`. Signup policy is `open`, `allowlist` or
  `invite_only`. The hosted service runs `open`.
- Admin users are the users the server is started with as `--admin-users`,
  each a login (`alice`) or a name
  qualified by the sign-in provider that knows the user by it
  (`github:alice`). Logins are unique without regard to case, so a login is
  one account, but it is whichever account took the name first from any
  enabled provider; the qualified form is matched against the name kept on
  the identity, so it holds with several providers and whatever login the
  account got here. Admin users can read the whole instance through
  `AdminService` (users, organizations, repositories, counts of runners and
  runs), and they act as instance admins, so the shared GitHub App is
  never stranded on whichever account signed in first after a reset; the
  admin pages themselves are not stored in the database, so no API call
  and no sign-in order can grant them. Their requests are the one place a
  signed-in caller reads across organizations: the interceptor checks the
  caller and lifts the organization scope for those methods only.
- Every tenant table carries `org_id`. All queries go through one store layer
  that requires an org scope, with Postgres row-level security as a second
  barrier.
- How the second barrier works: tenant tables have a policy that shows only
  rows of the organization the database connection is scoped to. The scope is
  chosen once per API request, in the gRPC interceptor, from the organization
  the request names and the caller's membership of it, before any handler
  runs; it is applied to the connection as it leaves the pool. Requests that
  name no organization see no tenant rows. The server's own work (dispatcher,
  webhooks, sign-in, provider callbacks, runner tunnels) runs unrestricted,
  as does a write to the instance-wide GitHub App after the instance-admin
  check. A query with no scope at all is an error, not unrestricted. Because
  policies do not bind a table's owner or a superuser, scoped requests switch
  to a role that cannot log in, `reagent_tenant`.
- Each org has a concurrent-run limit and a queue of its own, so one tenant
  cannot starve another.

## Code providers

A code provider hosts repositories and pull requests. GitHub is the only one
implemented, and the UI is written for GitHub, but the API, the schema and the
internal interfaces are provider-neutral so that GitLab, Gitea or Bitbucket can
be added without breaking changes.

- Every API message that refers to a provider carries a `CodeProviderKind`.
  Adding a provider adds an enum value, not a parallel set of messages.
- `CodeProviderService` exposes connections, installations and repositories in
  neutral terms. A *connection* is one configured integration: for GitHub it
  is a GitHub App. Provider-specific settings live in a `oneof` on the
  connection (`github` today).
- Sign-in is a list of identity providers returned by `GetAuthConfig`, with
  routes of the form `/auth/{provider}/login`. Users are linked to providers
  through an `identities` table, so a user is not tied to GitHub.
- Webhooks arrive at `/webhooks/{kind}`, one endpoint per provider kind. The
  connection is identified from the delivery itself (for GitHub, the app ID
  header) and the signature is then checked with that connection's secret. One
  fixed URL per kind also works through a webhook relay in development.
- The runner protocol is already neutral: a job carries a clone URL, SHAs and
  a short-lived git token.
- Inside the server, everything provider-specific sits behind one interface:

```go
type CodeProvider interface {
    Kind() Kind
    VerifyWebhook(r *http.Request, conn Connection) ([]byte, error)
    ParseEvent(headers http.Header, body []byte) (Event, error) // neutral PR and comment events
    CloneToken(ctx context.Context, repo Repository) (token string, expires time.Time, err error)
    PostReview(ctx context.Context, pr PullRequest, review Review) error
    SetStatus(ctx context.Context, pr PullRequest, status Status) error
    ListRepositories(ctx context.Context, inst Installation) ([]Repository, error)
}
```

What differs most between providers is how access is granted (a GitHub App
installation, a GitLab group token, a Bitbucket workspace app). That is why
connections and installations are modelled separately and the installation
carries an opaque `external_id`.

### GitHub Apps

On GitHub a connection is a GitHub App. There are two kinds, both stored in
`code_provider_connections`.

**Instance app.** One per instance. Used for login and as the default for
repository access. Created on first boot through the GitHub App manifest flow,
or by supplying existing credentials.

**Org app.** Optional, owned by one org, added by an org owner through the
manifest flow or by pasting credentials. Used only for repository access and
posting reviews. It gives the org its own bot identity, its own rate limits,
custody of the private key, and support for a GitHub Enterprise Server host
(`base_url` on the connection).

An app connected from pasted credentials is checked before it is stored: the
server signs a token with the key and reads the app from GitHub, which yields
its name and numeric ID and proves the key is the app's. The client secret is
checked the same way. The same call later reports the app's permissions and
events, which `CheckConnection` compares with what the manifest would have
asked for; the two lists come from one place in the code. Each installation is
checked as well, because an account keeps its old permissions until an owner
accepts the app's new ones.

Rules:

- All apps share the `/webhooks/github` endpoint. A delivery names its app in
  the `X-GitHub-Hook-Installation-Target-ID` header and is verified with that
  app's secret before the body is trusted.
- An installation row references the app it came from and belongs to exactly
  one org.
- Apps are created with "request user authorization during installation", so
  GitHub returns the installing user with an OAuth code as well as the
  installation ID. The server exchanges the code and asks GitHub whether that
  user can see the installation; only then is it bound to the org the flow was
  started from. The `installation_id` in the redirect is never trusted by
  itself, and a webhook alone never binds an installation.
- The same check is used for org-owned apps, which keeps one code path.
- An installation belongs to one org. Binding one that another org holds is
  refused.
- The instance app also serves as the GitHub sign-in app, so creating it is
  the only setup GitHub sign-in needs.
- When an org app is added, the server checks its permissions and events
  against what faros needs and reports what is missing.

Required permissions: contents write (to push to the pull requests the
reviewer opens; every token a runner gets is narrowed to read), pull requests
write, checks write, issues write (for reactions and answers on the
conversation), actions read and statuses read (to see how checks on the
reviewer's own pull requests went), metadata read. Events: `pull_request`,
`issue_comment`, `pull_request_review_comment`, `installation`,
`installation_repositories`.

### GitHub users

An app reviews only where it is installed, and installing takes an owner of
the account. For repositories where that will not happen, such as an upstream
open source project, a connection can instead be a GitHub user (kind
`github_user`): the personal access token of an ordinary account, the user's
own or a machine user. It always belongs to one org, and one account can be
connected once per server, since two orgs polling as the same account would
both answer the same comment.

What differs from an app:

- **Repositories are added by hand.** GitHub does not list what an account may
  review. `ImportRepository` takes `owner/name` or a URL, reads the repository
  with the token and stores it. So that the rest of the model holds, the
  connection has one stand-in installation, for the account itself, and the
  repositories hang off it. A repository already covered by an app is refused,
  or it would be reviewed twice.
- **Comments are polled.** No webhooks arrive. The server reads the comments
  of each such repository about once a minute: those on the conversation
  (`GET /repos/{repo}/issues/comments?since=`) for review commands, and those
  on lines of the diff (`GET /repos/{repo}/pulls/comments?since=`) for
  commands and for replies to the reviewer (see Follow-ups). Each list is
  asked with the ETag of its last answer, so an unchanged repository costs no
  rate limit. The two share one cursor, which only moves when both were read. Repositories are
  claimed in the database before they are polled, which keeps replicas from
  polling the same one. The interval is set per connection
  (`poll_interval_seconds`), because the rate limit it spends is the token's.
  When GitHub rate limits the token, polling of that connection stops until
  the time GitHub gives and then goes on at twice the interval, up to an hour.
  The doubled value is kept apart from the chosen one (`poll_backoff_seconds`)
  and the UI offers it as the new setting; saving any interval clears it. It
  never shrinks by itself: the cause is usually load that comes back. The
  repository's comments are polled rather than the
  account's notifications because GitHub does not notify an account of its own
  comments: someone reviewing through their own account could never ask.
- **Who may ask is a list.** With an app, starting a review by comment takes
  write access to the repository. Here the repository is someone else's, so
  the connection names the logins whose commands count (`trigger_logins`); the
  account itself is always among them. The command is `/review`, or
  `@<account> review`, which does not collide with another bot's `/review`.
  Commands found are recorded like webhook deliveries, with the comment's ID
  as the delivery ID, so each is acted on once.
- **A label can ask too.** The connection can name labels (`trigger_labels`).
  While it does, the poll also reads the repository's issue events
  (`GET /repos/{repo}/issues/events`), which say who applied which label to
  which pull request. The applier has to be in `trigger_logins`, as for a
  command; where a bot applies labels for people, that is the bot. The request
  is the label being applied, not the pull request carrying it, so a push
  starts nothing and applying it again asks again; the event's ID is the
  delivery ID. The list is newest first and takes no `since`, so the poll reads
  back to a cursor of its own (`poll_event_cursor`), which starts at the moment
  the first label is set.
- **Nothing starts on its own.** Pull requests are reviewed when asked for, by
  comment, by label or from the UI. Reviewing every pull request of someone else's
  repository is not a default worth having.
- **No status check.** GitHub lets only apps create checks. The review is
  posted as a comment review by the account.
- **The token cannot be narrowed.** See Security.

## Harness providers

```go
type HarnessProvider interface {
    Dispatch(ctx context.Context, job Job) (RunHandle, error)
    Cancel(ctx context.Context, id RunID) error
}
```

All three providers end in the same `runner` binary speaking the same protocol.

| Provider | Harness runs | Model credentials live | Tenant sets up |
|---|---|---|---|
| Tunnel | Tenant's device | On the device | One runner command |
| Agent | Tenant's cluster | In the tenant's cluster | One Helm install |
| Managed | The service's cluster | In the service, encrypted | Paste an endpoint and key |

**Tunnel provider.** A long-lived runner on a laptop, workstation or VM
registers itself with a token from the UI and waits for jobs. It uses the harness and
model credentials already present on that machine.

**Agent provider.** A `faros agent` Deployment in the tenant's cluster holds
an org-scoped token and dials out. For each job it creates a Kubernetes Job
from a template, mounting a Secret that holds the endpoint and key for the
tenant's model gateway. The runner in the pod dials the control plane with a
one-shot job token, does one run and exits. Model credentials stay in the
tenant's cluster.

**Managed provider.** The org stores a model endpoint and credential in the
service (Anthropic, OpenAI-compatible, Bedrock, Vertex, or a private gateway
URL). For each job the control plane creates a Job in its own cluster. This is
the lowest-effort option and the default offered at signup. On a self-hosted
instance the same provider runs pods in the instance's own cluster.

The managed provider runs untrusted PR code from many tenants on shared
infrastructure, so it has stricter rules than the other two:

- The pod never receives the model credential. It is given a per-run token and
  a base URL pointing at `faros proxy`, which authenticates the run, attaches
  the org's real credential and forwards the request. Code in the PR cannot
  read or exfiltrate the key, and the proxy can cap requests and tokens per
  run.
- Pods run under a sandboxed runtime (gVisor or Kata), on a dedicated node
  pool, in a namespace per org.
- Egress is limited to the GitHub host, the model proxy and the control plane.
  Package registries are reached through an allowlisted proxy, off by default.
- Each org has CPU, memory, wall-clock and concurrent-run limits, with a
  monthly compute budget on the free tier.

In all providers, pods run with no service account token, a read-only root
filesystem where the harness allows it, and resource limits.

### Runner registration

A runner exists in the control plane before it runs anywhere.

1. An org admin clicks "Create runner" in the UI (or runs `faros runner
   create`), giving it a name, labels and `max_parallel`. The runner appears as
   `pending`.
2. The UI shows a registration token once, inside a ready-to-copy command:
   `faros runner start --server URL --token rgr_…`. The token is single-use
   and expires after one hour if unused.
3. On first start the runner calls `Register` with the token. The server
   returns a long-lived runner credential, which the runner stores in its state
   directory (`0600`). The registration token is now spent.
4. The runner connects, reports its hostname, harnesses found and version, and
   the UI shows it as `online`.
5. Later starts need no flags; the runner reuses the stored credential.

The machine gets the `faros` binary from the server it will connect to:
`curl -fsSL URL/install.sh | sh`, shown above the command with the token. The
published server image carries the binary for Linux and macOS on amd64 and
arm64 and serves the archives at `/download/` with their SHA-256 checksums.
Installing a runner therefore needs nothing but the server: no access to the
source repository or its releases, which stays true for a self-hosted server
without internet access, and the runner is the server's own version. Both
routes are public; the binary holds no secrets. The checksum guards against a
broken download, not against a server that cannot be trusted: the runner
trusts that server with its reviews anyway.

Revoking a runner in the UI invalidates its credential and drops its
connection. A lost or expired registration token is replaced with "Regenerate
token" on a pending runner. Cluster agents register the same way, with the
token passed as a Helm value and the credential kept in a Secret.

### Transport: reverse dialer

Runners, cluster agents and pod runners have no public endpoint and accept no
inbound connections. Each one dials the control plane's public interface, and
the control plane then uses that connection in the reverse direction.

1. The runner opens an outbound TLS connection to the public endpoint on port
   443 and authenticates with its runner credential (or a one-shot job token
   for a pod).
2. The connection is upgraded to a tunnel and handed to a reverse dialer in the
   control plane, keyed by runner ID.
3. The runner serves gRPC on its end of the tunnel. The control plane is the
   gRPC client and reaches the runner by dialing through the reverse dialer.

So the network direction is runner to control plane, and the RPC direction is
control plane to runner. Dispatching a run is an ordinary RPC with a deadline,
a status and a response stream, not a message on a shared stream.

- The tunnel is an HTTP upgrade (WebSocket) so it passes corporate proxies and
  ordinary ingress controllers.
- The calls a runner and the CLI make to the control plane (registration,
  login, everything the CLI does) are gRPC carried inside a WebSocket on
  `/grpc`, for the same reason: plain gRPC is refused by some proxies,
  Cloudflare among them unless gRPC is switched on for the zone. The server
  still accepts plain gRPC on the same port.
- Both ends send keepalives. The runner reconnects with jittered backoff.
- A run survives a dropped tunnel: the runner keeps working and buffers events
  with sequence numbers, and the control plane resumes with `Attach` after
  reconnect. A run whose runner stays away past a grace period is failed and
  requeued.
- The control plane runs several replicas. The replica holding a runner's
  tunnel records that in Postgres, and the dispatcher routes the RPC to that
  replica over an internal endpoint.
- The tunnel can later carry other server-initiated calls, such as an
  interactive debug session, without protocol changes.

### Runner protocol

Two services. The first is served by the control plane on its public API; the
second is served by the runner over the tunnel.

```proto
// Served by the control plane. Called once, before any tunnel exists.
service RunnerRegistrationService {
  // Exchanges a single-use registration token for a runner credential.
  rpc Register(RegisterRequest) returns (RegisterResponse);
}

// Served by the runner over the reverse-dialed tunnel. Called by the
// control plane.
service RunnerService {
  rpc Info(InfoRequest) returns (RunnerInfo);  // labels, harnesses, max_parallel, version
  rpc Execute(JobAssignment) returns (stream RunMessage);
  rpc Attach(AttachRequest) returns (stream RunMessage);  // resume by run_id and seq
  rpc Cancel(CancelRequest) returns (CancelResponse);
}

message JobAssignment {
  string run_id = 1;
  string clone_url = 2;
  string base_sha = 3;
  string head_sha = 4;
  string git_token = 5;      // read-only, single repo, short-lived
  string harness = 6;        // claude-code | codex | opencode
  string prompt = 7;         // rendered
  repeated SkillBundle skills = 8;
  int64 timeout_seconds = 10;
  JobKind kind = 16;         // review | follow-up | digest (no checkout)
  bool may_change = 17;      // the harness may edit the checkout
}

message RunMessage {
  int64 seq = 1;
  oneof msg {
    RunEvent event = 2;      // progress and harness log lines
    RunResult result = 3;    // last message of the stream
  }
}

message RunResult {
  string run_id = 1;
  string summary = 2;
  repeated Finding findings = 3;
  string error = 4;
  string reply = 5;          // the answer of a follow-up
  Change change = 6;         // files the harness changed, and what to call the commit
}

message Finding {
  string path = 1;
  int32 start_line = 2;
  int32 end_line = 3;
  string severity = 4;       // info | warning | error
  string body = 5;
  string suggestion = 6;     // optional replacement text
}
```

### Harness adapter

Inside the runner, one adapter per harness. Each adapter:

1. Installs the skill bundles into the harness's skills directory.
2. Runs the harness headless in the checkout with the rendered prompt.
3. Requires the result to match the `Finding` schema, retrying once on a
   malformed result.

## Rules, prompts, skills

- **Rule**: when to run and how. Events, path and label filters, draft
  handling, fork policy, which prompt, which skills, which harness, which
  provider and runner labels.
- **Prompt**: a versioned template rendered with PR metadata.
- **Skill**: a bundle of files, stored in Postgres or referenced from a git
  repository, mounted into the harness.

Resolution order is instance defaults, then org, then repo settings, then a
`.faros/` directory read from the PR's **base** branch. The PR head is never
a source of configuration. The resolved set is snapshotted on the run.

A built-in default rule and prompt review every non-draft PR, so an org gets
reviews before writing any configuration.

A review is a short list the author can act on. The fixed frame caps a review
at ten findings, most severe first, and asks for one finding per problem; the
default prompt reports bugs, breakage, missing tests, duplication and
security, and leaves style, harmless leftovers and alternative designs out.

**A review after a review.** A push to a reviewed pull request does not start
the review over. The new run's prompt carries the newest review that finished
for the pull request: the commit it was of, its summary and its findings, with
`git diff <that commit> HEAD` as the way to see what changed since. The rules
that come with it: check each earlier finding against the code as it is now
and repeat it only if it is still there; look for new problems only in what
the new commits introduce, break or expose, not in unchanged code that was
reviewed then; converge, so that fewer and more certain findings is the goal
and an all-minor remainder is reported as nothing. Without this each push got
a fresh model reading the whole diff, and a fresh list of small points with
it. The same section goes into a review asked for again at the same commit,
saying so, and into the prompt preview. Reviews that were cancelled or
superseded said nothing to anyone and are not carried.

## Review flow

1. Webhook arrives at `/webhooks/{kind}`. Signature is verified and
   the delivery is stored, deduplicated on delivery ID.
2. Rules are resolved for the repo. A run is created with its config snapshot
   and a check run is opened as in progress.
3. Any earlier run for the same PR that is still in flight is cancelled.
4. The dispatcher picks a provider and a runner in the same org and sends the
   assignment.
5. The runner clones, checks out the head, runs the harness and streams events.
6. The control plane validates the findings against the diff, posts one review
   with inline comments, and completes the check run.
7. A reply to one of the review's comments that mentions the reviewer
   creates a follow-up run with the thread as context; see Follow-ups.

Fork PRs do not run automatically. A member comments `/review` to approve a
specific head SHA. The exception is an org's **trusted fork authors**: GitHub
accounts named in the org's settings (`orgs.trusted_fork_authors`) whose fork
PRs are reviewed like PRs from the repository itself, in every repository with
auto review on. Everyone behind the code has to be trusted: the PR's author,
the owner of the fork the branch lives in (its collaborators can push to the
branch), and the sender of the event, so a push by someone else to a trusted
author's branch is not run until the author pushes again. Accounts are looked
up when the list is saved and matched by number, since a login can be renamed
and the old name taken by someone else.

## Follow-ups

A review can be argued with. Replying in the thread of a comment the reviewer
left on a line, mentioning the reviewer, starts a follow-up: the reviewer reads
the thread, checks the code as it is now, and answers in the thread.

- **What counts as a reply to the reviewer.** A comment on a line whose
  `in_reply_to_id` names a comment that came with a review a run posted, and
  that mentions the reviewer (the app's slug, or the account's login)
  anywhere in its own words: quoted lines and code are not looked at. People
  reply in the reviewer's threads to each other
  too; a reply without the mention is left alone, whoever it begins by
  addressing. Only a mention makes the server read the first comment from
  GitHub and look its review up among the runs' `review_url`s, so no comment
  IDs are stored and reviews posted before follow-ups existed work too.
  Replies on a pull request no run ever reviewed are dropped before any
  request is made.
- **Who may ask.** Whoever may start a review by comment: write access with an
  app, the connection's `trigger_logins` with a GitHub user. A follow-up runs
  the harness over the pull request's code, at its current head, like a
  review does. On a pull request from a fork the reply is the approval to do
  that, as `/review` is.
- **The reviewer's own replies.** With an app they are written by a bot and
  ignored as such. A GitHub user shares its login with a person, so every
  reply the reviewer posts ends in a marker that does not render
  (`<!-- faros:reply -->`; `<!-- reagent:reply -->` from before the rename is still recognised), and a comment carrying it is never answered.
- **It is a run.** A follow-up is a row in `runs` with `kind = 'follow_up'`,
  the ID of the comment that started the thread and of the reply it answers.
  It goes through the same queue, dispatcher, runners, limits and log as a
  review, with the configuration a review of that pull request would get
  (runner labels, skills, model credential). It has no findings and no status
  check: the answer is kept in `summary` and the link to it in `review_url`.
- **The prompt** is built by the server, with a fixed frame like a review's:
  where the checkout is and what changed since the reviewed commit, the
  instructions the review followed, the reviewer's comment with its diff
  hunk, then the thread (the first comment and the latest replies, bounded),
  each message fenced. The rules and the answer format come after the thread,
  and the answer is `{"reply": "<Markdown>"}`. The assignment says
  `kind = FOLLOW_UP`, which makes the runner ask the harness for that shape
  and, on a deep-dive runner, append a note that asks for the one run that
  settles the question instead of a review's whole list.
- **Posting.** The reply is posted under the comment that started the thread
  (GitHub keeps threads flat), with mentions defused like everything the
  model writes. An empty reply means the reviewer found nothing addressed to
  it; the run succeeds and nothing is posted. A follow-up that fails, or
  waits too long for a runner, says so in the thread.
- **On the conversation.** A comment that starts with a mention of the
  reviewer (the app's slug, or the account's login) is a follow-up too,
  answered with a comment there. Its prompt carries the latest review's
  summary and findings in place of a thread. This is how findings that are
  only in a review's summary are asked about. Lines of slash commands for
  other bots (`/ok-to-test`, `/lgtm`) before the mention are skipped.
- **On a line, in a new thread.** A comment on a line with no
  `in_reply_to_id` that starts with a mention of the reviewer is a question
  about that line. It is answered with a reply under that comment. Its prompt
  carries the comment's path, line and diff hunk, and, like a comment on the
  conversation, the latest review's summary and findings. As on the
  conversation, no earlier review is needed. A mention later in such a
  comment does not count: it may be someone pointing at the reviewer.
- **On a line, in someone else's thread.** A reply in a thread the reviewer
  did not start, that starts with a mention of it, is answered in that
  thread. Its prompt carries the thread, the first comment's path, line and
  diff hunk, and the latest review's summary and findings, if there is a
  review. Only the reply marker tells the reviewer's own messages there. A
  mention later in such a reply does not count.
- **Links to threads.** The harness cannot reach GitHub, so a follow-up
  that links to a comment on a line of the same pull request
  (`#discussion_r…`, `/files#r…`) is given that comment's thread, read by
  the server: up to three threads, each once, not counting the one the
  comment is in. The linked comments are looked up in the pull request's
  line comments, listed once for the follow-up however many links it has,
  so a link costs no request of its own and one to a comment on another
  pull request finds nothing. Links in quoted lines or code are not read. A
  link that cannot be read is left out.
- **Backports.** A comment that names branches after "backport" or
  "cherry-pick" ("backport this to release-0.33 and release-0.34") asks for
  the pull request's change on those branches. The server reads the branch
  names, not the harness: a backport is a different checkout, decided before
  the run is queued. Each branch is a row in `follow_ups` with `backport_to`
  set, waiting for the merge or started at once on a merged pull request, and
  answered without a run when the branch does not exist or is the pull
  request's own. The run checks out the head of the target branch
  (`head_ref = refs/heads/<branch>`), with the merge commit as `base_sha` and
  the pull request's last commit in `pr_head_sha`; the assignment carries them
  as `pick_sha` and `pick_head_sha`, and the runner cherry-picks the change in
  before the harness runs, without a commit, leaving conflict markers: for a
  merge commit, what it merged; for a squash or a rebase merge, the pull
  request's own commits, so that a rebase merge's earlier commits are not
  lost. The result reports `picked_sha`, and the server refuses a result from
  a runner that did not cherry-pick. The pull request is opened against the
  target branch, on a `faros/backport-<n>-<run>` branch, and is an owned pull
  request like any other: its rebase squashes it onto the target branch's
  head, since that is its base.

## Pull requests the reviewer opens

A follow-up's answer can be a change. Asked to make one ("can you open a
follow-up PR for this?"), the reviewer edits the checkout and the server opens
a pull request from what it changed. That pull request is the reviewer's own:
it keeps working on it until its checks pass and its own review has nothing to
fix.

- **Who decides that a pull request was asked for** is the harness, from the
  wording. Every follow-up may edit the checkout (`may_change`), and its
  answer has a commit message, a title and a description besides the reply.
  Without a commit message whatever it edited is scratch work and is dropped.
- **The runner does not push.** It runs the pull request's code and gets a
  token that can only read, as for a review. It reports the files that differ
  from the commit it checked out; the server writes blobs, a tree and a
  commit through the Git data API with a token narrowed to that repository,
  on top of the commit the run checked out.
- **Reading the checkout back** assumes the harness, and with deep dive
  whatever it ran, is hostile. The commit's files are listed before the
  harness starts. Afterwards files are read through an `os.Root`, so a path
  that leaves the checkout through a symbolic link reads as gone. Git is
  asked only which new files are not ignored, with the repository's
  configuration put back to what it was, since a configuration can name
  commands for git to run. Without deep dive the harness edits through its
  file tools, which are allowed inside the checkout only and not in `.git`.
- **What the server refuses**: paths outside the repository or under `.git`,
  anything under `.github/workflows` (a workflow runs with the repository's
  secrets, and the app has no `workflows` permission anyway), unknown file
  modes, and changes over the size limits.
- **Where it goes.** The branch is `faros/pr-<number>-<run>`. The pull
  request targets the branch of the pull request it was asked on, so it
  shows only the change and GitHub retargets it when that one merges. When
  its pull request is no longer open, it targets the base branch. When that
  branch is in a fork and its pull request is open, there is nowhere to put
  it: a pull request from the fork's head into the base branch would carry
  all of the fork's commits with the change, a second copy of the pull
  request to review and merge. The change waits for the merge instead,
  however it was asked for (`changeMustWait`): the prompt says so, the server
  records the request from wording that may ask for a change (`follow-up`,
  `pull request`, `PR`, `fix`, `patch`), and a change the harness makes
  anyway is not opened but recorded for after the merge, its title and
  description as what is to be done.
- **State** is a row in `owned_pull_requests`: state (open, merged, closed,
  released), phase (working, checking, ready, stopped), head commit, attempts.
  The Follow-ups page of the UI lists the open ones.
- **The loop.** A watcher claims each open row at an interval (30 seconds
  while something is awaited, five minutes otherwise) and reads the pull
  request, its check runs and its commit statuses. Polling, because commit
  statuses arrive on no event the app subscribes to and a GitHub user gets no
  events at all. It then does one of:
  - merged or closed at the provider: record it and stop;
  - someone else pushed: take the new head and check that;
  - a person's comment is waiting: queue an iteration with the comments;
  - the review of the head commit is not finished: wait (and start it if
    nobody did);
  - it conflicts with its base (GitHub's `mergeable` is false and
    `mergeable_state` is `dirty`), even when it was ready: queue a rebase
    (below), counted like any iteration nobody asked for;
  - a check failed, or the review has errors or warnings: queue an iteration
    with the failures (with the end of the job's log, see below) and the
    findings, unless the attempts are used up, in which case stop and say so;
  - checks still running, or none yet shortly after a push: wait;
  - otherwise: ready, said once on the pull request.
- **Logs of failed checks.** For a job of GitHub Actions the log is read from
  GitHub. A Prow job is a commit status whose link leads to Deck. That link
  is taken to be public, and the log is read from where it points: Deck's
  `/log?job=&id=`, or `build-log.txt` in the bucket for logs on Google Cloud
  Storage. The server never reaches a Prow any other way, and has no
  setting for one. Since a status link is written by whoever can set a
  status, the fetch is confined: https only, the link must be a job's on
  this pull request, connections are refused to any address that is not on
  the public internet (checked on the resolved address when dialling), no
  proxy, no redirects. A Prow behind a login yields no log. Prow's `tide`
  status is left out of the checks, and a pull request labelled
  `needs-ok-to-test` with no checks is waiting, not green.
- **An iteration** is a run of kind `iteration` on the reviewer's pull
  request. To the runner it is a follow-up that may change the code. Its
  commit is pushed to the branch without force, so a branch that moved fails
  the push and the next look takes the new head. An iteration nobody asked
  for that changes nothing stops the loop: the same thing would fail again.
  What people asked comes first in its prompt; a failure no edit can fix (a
  sign-off, a CI outage) gets one sentence in the reply.
- **A rebase** is an iteration that brings the pull request up to date with
  its base, queued when it conflicts or when a comment asks for one
  ("rebase", "update the branch", "resolve the conflicts"). The harness can
  run only read-only git, so the runner does the merge: the run checks out
  the head of the base branch, and the job's `squash_sha`, the pull
  request's head, is applied to the files with `git merge --squash` before
  the harness starts, conflicts left marked and listed in the prompt; the
  index is reset so the files the pull request adds read as new. What the
  harness leaves becomes one commit on the base head, which replaces the
  branch (a forced update, only while the branch is still at the head the
  run started from; the branch is the reviewer's own). The runner echoes
  `squashed_sha` in its result, and without it nothing is pushed: a runner
  that does not know `squash_sha` would replace the branch without the pull
  request's change. A rebase is told apart from other iterations by its
  checkout, `refs/heads/<base>`, so it needs no column of its own.
- **Comments on it** from people who may ask (on a line; on the conversation
  when they mention the reviewer) are not answered one by one. They mark the
  row, and the next iteration reads everything said since the last one, does
  what is asked and answers in one comment. Attempts start over, since a
  person asked.
- **Merging** is never done by the reviewer.
- **For after the merge.** Asked to make the change once the pull request is
  merged ("once this merges, open a follow-up PR that tightens the
  validation"), the reviewer does not make it then: a stacked pull request
  would sit on a branch about to go, and the change belongs on the merged
  code. The harness writes down what is to be done, in its own words and in
  full, as `after_merge` in its answer, and the reply says the pull request
  will be opened once this one is merged. The server notices the wording as
  well (`once`, `after`, `when` ... `merged`, `post-merge`, outside quotes
  and code) and records the follow-up when the run is queued, in the
  person's words, so that the request is in the queue from the moment it is
  made and stays there if the run fails or times out; the harness's note
  replaces those words when it comes, and a retry of that run keeps the
  link. The wording is loose ("after this merges, will the old entries still
  be read?"), so a run that answers without asking for anything after the
  merge withdraws what the wording recorded, as does one that opens a pull
  request right away. Only a run that fails leaves it standing.
- **Added by hand.** A follow-up can also be added from the UI: a
  repository, a pull request and what to do, in the words of whoever adds
  it. Its answer goes on the pull request's conversation. One added on a
  pull request closed without being merged is marked `unmerged`: there is no
  merge to wait for, so it is taken up at the next look like a merged one,
  with the closed pull request's last commit as the run's base instead of a
  merge commit (GitHub keeps it under `refs/pull/<n>/head`), so the change
  can bring its work over.
- **A follow-up that waits** is a row in `follow_ups`: the pull request, who
  asked, the task, where it was asked, and a state (waiting, working, done,
  failed, dropped). The watcher that looks after the reviewer's pull
  requests reads each waiting one's pull request every five minutes; an
  app's `closed` webhook brings that forward. Merged: a run of kind
  `follow_up` is queued at the head of the base branch, with the merge
  commit as its base so the prompt can point at it. Its prompt carries the
  task and what was said on the pull request (its threads on lines and its
  conversation, bots left out, the reviewer's own marked), since the task
  usually points at them ("take up alice's comments"). Closed without being
  merged while waiting: dropped, and said so where it was asked. A comment
  to the reviewer on a pull request that is merged or closed is answered on
  the head of the base branch, not on the pull request's old head, with the
  merge commit (or, unmerged, the pull request's last commit) fetched as the
  run's base: a change made on the old head would bring a squashed or
  rebased pull request's commits in again. The run's change becomes
  a pull request into the base branch, owned and looked after like any
  other; the answer goes where the request was made. A run that fails
  leaves the follow-up for a person, who retries the run; the rerun takes
  it up. A run that is cancelled or lost is noticed at the next look. The
  run that does a follow-up carries `runs.follow_up_id` and is a thread of
  its own: it neither replaces nor is replaced by another run on the pull
  request, so two follow-ups on one pull request both get done and a
  question asked there meanwhile stops neither. The watcher moves a
  follow-up only from the state it read it in, so a person dropping one
  while its pull request is being read wins, and the run queued for it is
  cancelled. The Follow-ups page lists waiting, working and failed
  follow-ups next to the open pull requests; Drop tells the reviewer not to
  do one.
- **Tracked as an issue.** With `repositories.follow_up_issues` on (off by
  default; the Repositories page and `UpdateRepository`), a waiting
  follow-up is mirrored as an issue in the repository, so its people see
  what the reviewer still owes without opening faros. `follow_ups` keeps
  the issue (`issue_number`, `issue_url`), why there is none
  (`issue_note`), and the last of its comments read
  (`issue_seen_comment`). The issue is opened when the follow-up is
  settled: when the run that recorded it answers, or when it is added from
  the UI. One recorded from the wording alone is not tracked until its run
  answers, which may find nothing asked for. A claim on `issue_note`
  (`opening`, with `issue_claimed_at`) keeps two servers from opening two;
  it expires after ten minutes, so a server that died while opening one does
  not block it for good, and the issue opened is written down with retries,
  since one not written down is never synced or closed. Every look at a waiting
  follow-up reads its issue first: closed by a person, the follow-up is
  dropped and that is said on the pull request; comments that mention the
  reviewer, from people who may ask, are added to the task; one that would
  take the task past its limit is answered on the issue instead. The pull
  request the follow-up's run opens says `Fixes #<issue>`, and a comment
  on the issue links to it. GitHub acts on `Fixes` only for a merge into
  the default branch, so the watcher of the reviewer's pull requests (and
  the `closed` webhook) closes the issue itself when that pull request is
  merged or closed, after checking it is not closed already. A follow-up
  done without one, or dropped from the UI, by the pull request's closing,
  or because the answer asked for nothing, closes the issue with a comment
  saying why (completed, or not planned). One that fails, wherever that is
  recorded, says so on the issue and leaves it open for a retry. An issue that cannot be opened, as when issues are off in the
  repository, is not tried again: the follow-up goes on without one. The
  app's `issues: write` already covers all of it.

## Digests

GitHub's notifications tell a person everything once; what they want is to be
told what needs them, and told again while it still does. A digest does that:
on a schedule the server reads what happened in the repositories it names
since it last looked, works out what concerns the person, and the harness
turns that into a short message from a prompt the person wrote, sent to a
webhook. The message reads like

> alice opened kcp-dev/kcp#3412 "Cache server: shard by cluster" and asked
> you to review it.
> kcp-dev/kcp#3390 "Fix shard migration" has had no review from anyone for
> 4 days.
> bob answered your comment on kcp-dev/kcp#3401 (the thread on
> pkg/server/options.go).
> New issue in kcp-dev/kcp: #3415 "APIBinding stuck in Pending after upgrade".

It replaces notifications, not the review bot: nothing is reviewed or posted
on GitHub by a digest.

- **It is configured, not asked for.** A digest belongs to an org and names a
  connection, the repositories to watch, the login it is about, a prompt, a
  schedule and a webhook. The connection is usually a
  GitHub user (a personal access token): most of what a person follows is
  upstream, where no app will be installed, and a person's token sees what
  the person sees. The repositories are the digest's own list, read with the
  token; none has to be imported for reviews, and one that is covered by an
  app or reviewed through the token is fine too. A digest reads only through
  a GitHub user connection today; reading the installed repositories through
  an app's token is a later step.
- **Each repository says what else to tell about.** Every repository tells
  about what involves the login: asked to review, mentioned, assigned,
  author, or in a thread. A repository one maintains wants more, so each has
  three switches: `new prs` (every pull request opened, by anyone), `new
  issues` (every issue opened) and `unreviewed prs` (every pull request
  nobody has reviewed for the stale period, not only the login's own, said
  again until someone does). These are settings and not only words in the
  prompt because the server, which never calls a model, has to know what to
  read and what to hand the harness: every pull request of a busy repository
  is hundreds of events a day, and without the switches the bound below
  would drop the person's own things among them. The prompt refines what the
  switches let through ("in kcp-dev/kcp, issues only when they mention a
  crash; skip release-please"). The repositories are written as a list, one
  per line: `owner/name`, or `owner/name: new prs, unreviewed prs`.
- **The server reads what happened, and remembers it.** Each tick reads, for
  each repository, the issues and pull requests updated since the digest's
  cursor (`GET /repos/{repo}/issues?since=&sort=updated`, which lists both),
  their comments and review comments since the cursor (as polling does, with
  ETags), and for each pull request the login is part of its reviews, review
  requests, head and combined check state. From that it derives events that
  concern the login, each with a key so it is known again:
  - a pull request or issue was opened (`opened`), by whom;
  - the login was asked to review (`review_requested`), directly or through
    a team, or mentioned (`mentioned`), or assigned (`assigned`);
  - someone wrote in a thread the login is in, or on a pull request or issue
    the login commented on, since the login's last word there (`replied`);
  - a pull request the login reviewed got new commits (`pushed`), or the
    author asked for a re-review;
  - a check on the login's own pull request went red (`checks_failed`), or a
    review on it asked for changes (`changes_requested`);
  - something is waiting on the login (`waiting`): asked to review and not
    reviewed since, or the login's own pull request with changes requested
    and no push since;
  - a pull request has had no review from anyone (`stale`): no review and
    no comment on a line, from anybody, for longer than the digest's
    `stale_after` (four days by default) since it was opened or last pushed.
    Always for the login's own pull requests; with `unreviewed prs` for
    every pull request of the repository that is not a draft.
  `opened` is derived for what involves the login and, with `new prs` or
  `new issues`, for everything of that kind; the rest for the login alone. The first five are things that happened and
  are found by moving the cursor. The last two are states, found by looking
  at what is open, and they are the ones that are said again. Each event the server has told the person
  about is kept in `digest_items` with when it was first seen and last sent,
  so a new push on a stale pull request is new and a stale pull request that
  was mentioned yesterday is "still". How often a state is repeated is
  `remind_every` (a day by default); a thing that happened is told once.
  The events of one tick are bounded (`digestMaxEvents`, a hundred) and the
  oldest dropped first, with a note in the prompt.
- **The harness writes the message.** The control plane never calls a model,
  so a digest is a run of kind `digest`, queued, dispatched and logged like a
  review on a runner of the org (rule labels apply, no deep dive). It has no
  checkout: the assignment carries no `clone_url`, the runner gives the
  harness an empty workspace, and everything it knows is in the prompt. The
  prompt has the fixed frame every run has: what a digest is, the date and
  time in the digest's time zone, the login, then the person's own text
  ("skip dependabot and release-please; issues only when they mention a
  crash; remind me about stale reviews once a day, in the morning; one line
  each, bluntest first"), then the events as a fenced JSON document, each
  with its repository, number, title, author, URL, what happened, when, and
  when it was last said if it was. The answer is `{"items": [{"key",
  "text"}], "note"}`: the key is one of the events', so the harness picks
  and phrases and cannot invent anything, and an item with a key the server
  did not send is dropped. The text is one line. The note is an optional
  line about the whole. The harness decides what to leave out; it is what
  the prompt is for. Without a harness this would still be a useful list,
  and the UI shows the events themselves next to the message.
- **Schedule** is an interval of an hour or more, or one or more times of day
  on chosen weekdays, in a time zone; `next_due_at` is computed from it and
  the row claimed the way `owned_pull_requests` are, so replicas do not send
  the same digest twice. A tick that finds no events and nothing due for a
  reminder queues no run and sends nothing. "Run now" from the UI starts a
  look outside the schedule, in the background under the same claim, since
  reading every repository can outlast a request. At most one digest run is
  active per digest; a due time that arrives while one runs is skipped, not
  queued. The dispatcher hands digest runs only to runners from the release
  that knows the kind; an older one would take the run for a review and fail
  it. The cursor
  moves only when the run was sent or found nothing to say, so a failed run
  tells the same things next time rather than losing them.
- **Delivery.** The server POSTs JSON to the webhook: the digest's name, the
  login, when it ran, the items with the event's repository, number, title,
  author, kind and URL beside the harness's line, and the note. It is signed
  with the digest's secret like GitHub signs its own
  (`X-Faros-Signature-256: sha256=<hmac>`), the secret write-only like
  every secret. `format = slack` sends the same rendered as a Slack message
  (`text` in mrkdwn with a link per item) for Slack and Mattermost incoming
  webhooks, and `format = discord` as Discord messages (`content`, at most
  2000 characters each, so a long digest is split between repositories, or
  between lines where it must, and posted in order; past ten messages the
  rest is counted). A webhook that answers 429 with Retry-After is retried
  after the time it gave. The text, Slack and Discord renderings group
  the lines by repository, owners together, in the reviewer's order within a
  repository. `format = json` keeps the reviewer's order: each item names
  its repository, so a receiver can group them itself. The run keeps the
  lines with what each is about (`runs.digest_message`), and its page shows
  them grouped with a link per line. The run keeps them even when delivery
  fails, so a message that never arrived can still be read there. A format a webhook's
  host is known not to take is refused when the digest is saved, not on
  every delivery. A failed POST is retried three
  times with backoff; each attempt is kept (`digest_deliveries`, with status
  code and the start of the answer) and shown.
- **The webhook URL is someone else's server.** Delivery is an outbound
  request from the control plane with a body the model wrote, so the URL is
  checked when saved and again when resolved before each send: `https` only,
  no loopback, link-local or private addresses, no redirects followed. A
  self-hoster whose Slack relay lives on the LAN can allow private ranges
  with `--webhook-allow-private`. The body carries no token, no diff and no
  comment text, only what the digest says; the items link to GitHub.
- **Rate limit.** Reading is four list requests per repository per look,
  plus a bounded number of lookups (reviews, checks, the comments of one
  thread; forty per repository), from the token's limit, which the account
  shares with everything else; a digest of thirty repositories every hour is
  well inside it. When GitHub rate limits the token, the digest records it
  and waits until the time GitHub gives before looking again. The lists are
  not yet asked with ETags, as polling's are.
- **It is also a page.** The Digests page lists each digest with its last
  message, the events behind it, what is being reminded about and the
  deliveries; every digest run shows on the Runs page with the message in
  place of findings. A digest with no webhook URL is read there.
- **Not in v1.** Acting from the message (approving, replying, starting a
  review of an item); digests per person rather than per org; reading
  GitHub's own notifications (they miss the token's own comments, and the
  repositories are the source of truth anyway); events from commits, releases
  and discussions.

## Concurrency

The unit of work is one run for one PR at one head SHA.

**Per PR.** At most one review is active per PR. A new push cancels the active
run, and queued runs for the same PR collapse to the latest head SHA, so a
burst of pushes produces one review. Follow-ups are counted apart: a
follow-up and a review do not replace each other, and at most one follow-up
is active per thread, the one for the latest reply. A pull request the
reviewer opened has at most one iteration at a time, and a digest has at most
one run; a due time that arrives while one runs is skipped.

**Agent and managed providers.** Each run gets its own pod, which exits when
the run ends. Different PRs run in parallel up to the org's
`max_concurrent_runs`; runs beyond that wait in the org's queue.

**Tunnel provider.** Each runner has a `max_parallel` setting, default 1.

- At 1 the runner is single-threaded: it takes one run at a time and the rest
  queue in the control plane.
- Above 1 the runner takes that many runs at once, each in its own workspace
  directory with its own clone, so runs cannot see each other's files.
- The runner reports its capacity when it connects, and the dispatcher only
  assigns a run to a runner with a free slot.
- With several runners in an org, a run goes to any matching runner with a free
  slot.

**Queueing.** Runs are dispatched oldest first within an org, and orgs are
served round-robin. While a run waits, its check run shows "queued" and why
(no runner online, runner busy, org limit reached). A run that waits longer
than the org's queue timeout, default 24 hours, is marked expired on the check
run instead of running against a stale head.

## Security

- A PR is untrusted code and untrusted prompt input, and the harness executes
  it. The runner therefore never holds a GitHub credential that can write.
  That holds for the pull requests the reviewer opens too: the runner hands
  back files, and the server, which runs none of the code, writes the commit.
- Git tokens are installation tokens narrowed to one repository with contents
  read, valid for at most an hour.
- A GitHub user connection is the exception. Its personal access token cannot
  be narrowed and does not expire by itself. A public repository is therefore
  cloned without credentials, and the token never leaves the server. A private
  one can only be cloned with the token, so the runner gets it for the fetch;
  as with any git token it is passed in git's environment and is not written
  where the harness can read it. Whoever connects such an account for private
  repositories is trusting the org's runners with that token.
- All GitHub writes happen in the control plane, after validating findings
  (paths exist in the diff, size limits, comment count limits).
- Runner, agent and job tokens are org-scoped and stored hashed.
- App private keys, webhook secrets, OAuth secrets and org model credentials
  are envelope-encrypted with an instance key supplied from a Kubernetes Secret
  or KMS. Model credentials are write-only in the API and are decrypted only by
  the model proxy.
- Tunnel runners execute PR code on a personal machine. The runner docs must
  say so, and the runner should support running each job in a container.

## Data model

```sql
users(id, login, name, email, avatar_url, instance_admin, created_at)
identities(provider, subject, user_id)             -- provider: github | dev
sessions(id, user_id, token_hash, user_agent, created_at, last_seen_at,
         expires_at)
cli_logins(id, code_hash, machine_name, user_id NULL, approved_at,
           expires_at)
orgs(id, slug, name, max_concurrent_runs, queue_timeout_seconds, trusted_fork_authors, created_at)
memberships(org_id, user_id, role)
invites(id, org_id, github_login, email, role, token_hash, expires_at)
api_tokens(id, org_id, user_id, name, token_hash, last_used_at)

code_provider_connections(id, org_id NULL, kind, base_url, name,
                          config, enc_secrets)     -- GitHub: app_id, slug, client_id;
                                                   -- secrets: private key, webhook and client secret
installations(id, connection_id, org_id, external_id, account_name,
              account_type, suspended_at)
repositories(id, org_id, installation_id, external_id, full_name,
             default_branch, enabled)

providers(id, org_id, kind, name, config)          -- tunnel | agent | managed
model_credentials(id, org_id, name, kind, base_url, enc_secret, created_by,
                  last_used_at)
usage(org_id, period, runs, cpu_seconds, model_requests)
runners(id, org_id, provider_id, name, labels, harnesses, max_parallel,
        status, registration_token_hash, registration_expires_at,
        credential_hash, hostname, last_seen_at, version)
runner_tunnels(runner_id, replica_addr, connected_at)

prompts(id, org_id, name, version, body)
skills(id, org_id, name, version, source, content)
rules(id, org_id, repository_id NULL, name, priority, match, action, enabled)

webhook_deliveries(id, connection_id, delivery_id UNIQUE, event, payload,
                   received_at, processed_at)
digests(id, org_id, connection_id, name, login, repositories, prompt,
        schedule, time_zone, stale_after, remind_every, webhook_url,
                                                   -- repositories: [{full_name, prs, issues, unreviewed}]
        enc_webhook_secret, format, enabled, cursor_at, next_due_at,
        checked_at, last_run_id, last_sent_at)
digest_items(digest_id, key, kind, repository, number, first_seen_at,
             last_sent_at, state)                  -- what has been said, and when
digest_deliveries(id, digest_id, run_id, attempt, status_code, response,
                  error, sent_at)
runs(id, org_id, repository_id, pr_number, base_sha, head_sha, trigger,
     status, runner_id, config_snapshot, check_run_id, started_at,
     finished_at, error)
run_events(id, run_id, seq, kind, payload, created_at)
findings(id, run_id, path, start_line, end_line, severity, body, suggestion,
         github_comment_id)
```

`code_provider_connections.org_id` is null for the instance connection. The job queue uses
[River](https://github.com/riverqueue/river) on the same database.

## API

The protobuf files in `api/proto/faros/v1` are the single source of truth for
the API. Go types, gRPC stubs, the REST gateway and the Swagger spec are all
generated from them; nothing in the API surface is written by hand.

Services:

| Service | Covers | REST |
|---|---|---|
| `AuthService` | login, session, current user | yes |
| `OrgService` | orgs, members, invites, API tokens | yes |
| `CodeProviderService` | connections (GitHub Apps), installations, repositories | yes |
| `HarnessProviderService` | harness providers, runners, model credentials | yes |
| `ConfigService` | rules, prompts, skills | yes |
| `RunService` | list, get, stream events, retry, cancel | yes |
| `AdminService` | the whole instance, read-only, for the server's admin users | yes |
| `RunnerRegistrationService` | runner and agent registration | no, gRPC only |
| `RunnerService` | served by runners over the tunnel | no, not on the public API |

Generation uses `protoc` with four plugins, run by `make proto`:

- `protoc-gen-go` and `protoc-gen-go-grpc` for messages and gRPC stubs.
- `protoc-gen-grpc-gateway` for the REST reverse proxy.
- `protoc-gen-openapiv2` for the Swagger (OpenAPI 2.0) spec, merged into one
  `api/openapi/faros.swagger.json`.

Conventions:

- REST routes are declared with `google.api.http` annotations on each RPC and
  live under `/api/v1`. The `google/api` protos are vendored in
  `third_party/`.
- Summaries, tags, auth schemes and field descriptions for Swagger come from
  `openapiv2` options and proto comments, so the spec is useful without manual
  edits.
- `protoc` and plugin versions are pinned in the repo and installed into
  `hack/tools/bin`, so every developer and CI generate identical output.
- Generated code is committed. CI runs `make proto` and fails on any diff.
- The package is versioned (`faros.v1`). Breaking changes go in a new
  package, not in place.

Serving:

- The server exposes gRPC and the gateway on one port. The gateway runs
  in-process and calls the gRPC services directly.
- Swagger UI is served at `/swagger` and the raw spec at
  `/api/v1/swagger.json`.
- `RunService.StreamEvents` is server-streaming; through the gateway it arrives
  as newline-delimited JSON. `RunnerService` is implemented by runners, not
  by the server, so it is absent from the gateway and from Swagger.
- The UI and the CLI use the same generated clients as third parties do.

## UI

Everything an org can configure is configurable in the web UI. The UI is a
client of the public REST API and has no private endpoints, so anything it does
can also be done from the CLI or a script.

**Stack.** A React and TypeScript single-page app built with Vite. Its API
client is generated from the Swagger spec, so it follows the protos. The build
output is embedded in the server binary and served from `/`.

**Sign-in.** Two kinds of identity provider: GitHub, and any OpenID Connect
issuer (Dex, Keycloak, Okta, Entra ID). An instance can enable either or both.
The GitHub steps below apply to OIDC with the issuer in place of GitHub; OIDC
uses the authorization code flow with PKCE and a nonce. Local development runs
Dex with fixed test users.

1. "Sign in with GitHub" starts the OAuth web flow of the instance GitHub App.
2. The callback creates or updates the user, creates the personal org on first
   login, and sets a session cookie (HttpOnly, Secure, SameSite=Lax).
3. Sessions are stored server-side and can be listed and revoked by the user.
4. State-changing requests from the browser require a CSRF token.
5. The CLI signs in through the browser too and receives an API token (see
   CLI).

The GitHub user token is kept only to verify installation access and is not
used to act on repositories. A user who signed in through OIDC has no GitHub
identity, so binding an installation of the instance app asks them to
authorize with GitHub once at that point.

**Onboarding.** First sign-in lands in a four-step wizard, which is the
"shortest path" goal made concrete:

1. Install the GitHub App and pick repositories.
2. Choose how to bring a harness: device runner, cluster agent, or model
   credentials. Each shows the one command or form it needs.
3. Wait for the runner to connect, or for the credential to validate.
4. Pick an open PR and run the first review.

**Pages.**

| Page | What it does |
|---|---|
| Runs | Runs across the org with status and queue reason; live harness log and findings for one run; retry and cancel |
| Repositories | Enable or disable repos, per-repo rule overrides, link to recent runs |
| Providers | Create providers; issue and revoke runner and agent tokens; runner status, labels and `max_parallel` |
| Model credentials | Add, test, rotate and delete credentials for the managed provider; values are never shown again |
| Rules | Create and order rules; a preview shows which rule would match a given PR |
| Prompts | Edit versioned prompts with a rendered preview against a real PR |
| Skills | Upload or link skill bundles and browse their files |
| GitHub Apps | Installations of the instance app; create or register an org-owned app; permission check results |
| Instance | Only for the server's admin users: totals and runs per day for the whole instance, and every user, organization and repository |
| Members | Invite, change role, remove; pending invites |
| Org settings | Concurrency limit, queue timeout, fork policy, usage |
| Account | Profile, sessions, API tokens |
| Instance admin | Signup policy, orgs, instance app, shared providers; instance admins only |

An org switcher is always visible, and every URL includes the org slug so
links can be shared.

## CLI

`faros` is the same binary as the server, runner and agent. As a CLI it talks
to the gRPC API with the generated clients and covers everything the UI does.

**Login.** One flow that works on a desktop and over SSH:

1. `faros login [--server URL]` asks the server for a login request and
   prints a URL and a short code, opening the browser when it can.
2. The user signs in with GitHub in the browser if needed, sees the code and
   the machine name, and approves.
3. The CLI, which has been polling, receives an API token named after the
   machine. It appears under Account in the UI and can be revoked there.

The server defaults to the hosted service. For CI, `FAROS_TOKEN` and
`FAROS_SERVER` replace login.

**Configuration.** `~/.config/faros/config.yaml` holds named contexts, each
with a server URL and a current org, so one machine can use the hosted service
and a self-hosted instance. Tokens go in the OS keychain, with a `0600` file as
fallback.

**Commands.**

| Command | Purpose |
|---|---|
| `login`, `logout`, `whoami` | Session |
| `context list\|use` | Switch server |
| `org list\|use\|create`, `org member list\|invite\|remove` | Orgs and members |
| `repo list\|enable\|disable` | Repositories |
| `provider list\|create\|delete` | Providers |
| `runner list\|create\|update\|delete` | Same as "Create runner" in the UI; prints the registration token |
| `runner start --token` | Register on first start, then run the runner on this machine |
| `agent install` | Print or apply the manifests for a cluster agent |
| `credential add\|test\|rotate\|delete` | Model credentials for the managed provider |
| `apply -f`, `get`, `delete` | Rules, prompts and skills as YAML files |
| `run list\|get\|logs -f\|retry\|cancel` | Inspect and control runs |
| `review <pr-url>` | Trigger a review and follow it |

`runner start` does not need `faros login`. It takes the registration token
from "Create runner" and registers itself (see Runner registration).

Rules, prompts and skills use one YAML format shared by `apply -f`, the
`.faros/` directory in a repository and the UI's export, so configuration can
move between them unchanged.

All listing commands accept `-o table|json|yaml`.

## Deployment and development

Kubernetes is the one deployment target. A Helm chart in `deploy/chart` is used
by the hosted service, by self-hosters and by local development.

Local development uses Tilt on a kind cluster:

- Builds the server image with live update so Go changes reload in place.
- Deploys the Helm chart with dev values and an in-cluster Postgres.
- Runs migrations as a Tilt resource.
- Runs the UI dev server with hot reload.
- Starts a webhook tunnel as a `local_resource` so a development GitHub App
  can reach the cluster, and prints the URL to put in the app.
- Starts one tunnel runner, one cluster agent and the model proxy against the
  dev instance, so all three providers are exercised on every change.

## Repository layout

```
api/proto/faros/v1/   protobuf definitions (source of truth)
api/gen/              generated Go, gRPC and gateway code
api/openapi/          generated Swagger spec
third_party/          vendored google/api and openapiv2 protos
hack/tools/           pinned protoc and plugins
cmd/faros/            single binary: server, runner, agent, CLI
pkg/cli/              commands
pkg/client/           gRPC client dialing
pkg/server/           API services, sign-in, tunnel endpoint
pkg/tunnel/           reverse dialer
pkg/codeprovider/     provider interface; github/ implementation
pkg/dispatch/         queue, harness provider interface, providers
pkg/runner/           runner and harness adapters
pkg/store/            Postgres access and migrations
ui/                   web UI
deploy/chart/         Helm chart
Tiltfile
```

## Milestones

1. Skeleton: Helm chart, Tiltfile, Postgres, protos, login, orgs and members.
2. Instance app through the manifest flow, installation binding, webhook
   ingest, repository sync.
3. Runner with the tunnel provider and the Claude Code adapter. First review
   posted end to end with the default rule.
4. Org-owned GitHub Apps.
5. Rules, prompts and skills with layering and `.faros/`.
6. Agent provider with the cluster agent.
7. Managed provider: model credentials, model proxy, sandboxed runtime, quotas.
8. Codex and OpenCode adapters, UI polish.

## Implementation status

Built and verified locally (binary against Postgres, and under Tilt on kind):

- Single binary with `server`, `runner start`, `login`, `whoami`, `org`,
  `runner`, `context` commands, and the web UI embedded.
- Protos, `make proto` with pinned protoc and plugins, REST gateway, Swagger.
- Sign-in through OIDC (verified against Dex), the development login, and
  GitHub OAuth (written but not yet run against GitHub), sessions, CSRF protection, API tokens,
  CLI login.
- Orgs, personal org on first sign-in, members and roles.
- Runners: create in the UI or CLI, single-use registration, credential,
  reverse-dialed tunnel, online status, revocation.
- UI: sign-in, org switcher, runners, members, account, CLI approval.
- Helm chart, Tiltfile with live update, a Dex sidecar and a dev runner.

- Code provider connections, installations, repositories and webhooks for
  GitHub, verified against github.com.
- The review pipeline: queue, dispatcher, `Execute` on the runner, the Claude
  Code adapter, review posting and status checks. Each piece is verified; see
  TODO.md for what has and has not run against GitHub.

Where the build departs from the design above:

- The queue is the `runs` table claimed with `SKIP LOCKED`, not River.
- A run is cancelled by the control plane ending its `Execute` call, which
  makes the runner kill the harness. There is no separate `Cancel` RPC yet.
- The harness is confined to reading the checkout and running read-only git
  commands, unless deep dive is on for the runner (below). Its file tools get
  no allow rule beyond the checkout and the directories added for it, and
  the credential locations the sandbox denies are denied to them as well:
  the runner user's own Claude Code settings are loaded and may allow reads
  anywhere under the home directory, and only a deny rule beats that. The
  runner logs each tool call at debug, and at info or above a call outside
  the checkout or one Claude Code refused.
- Deep dive is a setting of the runner (`runners.deep_dive`), sent with each
  job. With it the harness may run any command, confined by its own sandbox:
  writes only to the checkout, the runner's package cache and the temporary
  directory; no reads of credential locations or the runner's state; network
  only to package registries; model credentials removed from the commands'
  environment; no fallback to running unconfined. The runner appends the
  instructions for a deep dive to the prompt (build, test, reproduce,
  missing tests, duplicates), so they hold for every language and rule. This
  replaced per-language checks run by the runner, which could compile Go and
  parse other languages but never run a test.
- The Runners page flags runners whose release is older than the server's and
  gives the upgrade command: `/install.sh` followed by `faros runner
  restart`, which rewrites the installed service for the new binary.
- The harness loads only the runner user's own settings. Settings, hooks and
  MCP servers in the checkout are ignored, because the checkout is the pull
  request.
- Runs log by polling `ListRunLog`, not a server stream.

- Rules, prompts and skills at org level. Rules are an ordered list where the
  first enabled match decides, instead of layered merging. A prompt is the
  "what to look for" part only; the server wraps it in a fixed frame holding
  the diff instructions, the safety rules and the answer format. Skills are
  written to a directory beside the checkout and announced in the prompt,
  which works for any harness, instead of being installed into a
  harness-specific skills directory. From the repository only
  `.faros/review.md` on the base branch is read.

- Model credentials, ahead of the managed provider they were designed for. An
  org stores an endpoint and key; a rule or the org default selects one; the
  control plane sends it to the org's own runner for the duration of a run,
  and the runner hands it to the harness through its environment. This is the
  direct "secret to your AI factory" model, without the model proxy: the proxy
  remains the plan for the managed provider, where the harness runs on shared
  infrastructure. Safeguards in place: the secret is sealed at rest and never
  returned by the API, changing a credential's endpoint requires entering the
  key again, the runner strips its machine's own model settings before
  applying the org's, and it removes the secret from every log line, finding
  and error it sends back.
- Org settings (name, concurrency limit, queue timeout, trusted fork authors) and org deletion.

- The cluster agent (the "agent provider"). It departs from the design in one
  way that removed most of the work: the pod does not dial the control plane
  with a job token. The agent is a runner like any other, and the pod talks
  only to the agent, inside the cluster: it collects its job with a
  single-use token over TLS pinned to that agent's certificate, and reports
  back the same way. The control plane needed no change and never issues
  credentials to pods. A pod gets no service account token, runs non-root on
  a read-only root filesystem, and is deleted when the run ends or is
  cancelled.

- GitHub user connections: a personal access token instead of an app,
  repositories added by hand, comments polled for review commands. Verified
  against a stand-in for the GitHub API, in tests and by hand; not yet run
  against GitHub itself with a real token. Reviewing pull requests of such a
  repository without being asked (for example those opened by named people),
  and posting a review as a draft for the account's owner to submit, are not
  built.

Not built yet, in order: the managed provider; more harness adapters;
instance-level and in-repository rules.

Known gaps in what is built:

- Tunnels are held in memory per replica; routing between replicas
  (`runner_tunnels`) is not implemented, so run one replica.
- Row-level security does not cover `orgs` and `memberships`, which are read
  to decide a request's scope, nor the per-user tables. It relies on session
  state, so it does not work behind a connection pooler in transaction mode.
- CLI tokens are stored in a `0600` file, not the OS keychain.
- Members are added by login of a user who has already signed in; invites are
  not implemented. Sessions cannot be listed or revoked in the UI.
- Swagger UI loads its assets from a CDN.

## Open questions

- What does the free tier of the managed provider allow, given the service
  pays for that compute?
- Which credential kinds does the managed provider accept in v1?
- Skill storage: database blobs are simple, a git reference is easier to
  version. Support both, or pick one for v1?
- Should tunnel runners be required to isolate each job in a container, or is
  that opt-in?
