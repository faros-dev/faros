# TODO

Where the build stands against [DESIGN.md](DESIGN.md). Last updated 2026-12-01.

**Status in one line:** the control plane, sign-in, orgs, runners and the
tunnel work end to end. The GitHub App is created, installed and delivering
webhooks against real GitHub. Reviews work end to end: two have run on a real
pull request and posted to GitHub. The cluster agent is built but has not run
a real review. What remains is the managed provider, getting CI and releases
live, hardening, and convenience.

**Repository:** the initial commit is on `main` of
`github.com/faros-dev/faros` (2026-11-24). CI is not live yet (see section 1
and Open decisions).

**Not re-verified since the last large change:** no review has run since
row-level security went in on 2026-11-24. The API, the runner tunnel and the
dispatcher's polling work under it; a review end to end, and one started by a
webhook, have not been run.

Legend: `[x]` done and verified, `[~]` written but not verified or partial,
`[ ]` not started.

## 1. Foundation

- [x] Single `faros` binary: server, runner, CLI, embedded UI
- [x] Protos in `api/proto/faros/v1`, `make proto` with pinned protoc and plugins
- [x] gRPC and REST gateway on one port
- [x] Swagger spec generated and served at `/swagger`
- [x] Postgres store with embedded migrations
- [x] Helm chart
- [x] Tiltfile: kind, live update, in-cluster Postgres, Dex, dev runner
- [x] Production `Dockerfile`: server image and runner image both build and start
- [x] `make verify`: generated code is current, gofmt, vet, chart lint, UI build, all tests
- [x] Store tests against a real Postgres (`make test-db`), including a guard against two migrations sharing a number
- [~] CI on Prow: `.prow.yaml`, `hack/ci/prow/`, `OWNERS` here; served by the railgrid Prow (railgrid/ops `cicd/apps/railgrid-dev/prow/`). The repository moved to the public github.com/faros-dev/faros, so jobs clone anonymously and need no deploy key. Not live until the railgrid-prow GitHub App is installed on the faros-dev organization
- [~] Release pipeline: `.github/workflows/publish.yaml` publishes the two images and the two charts when a `v*` tag is pushed (written, never run; chart packaging checked locally). Until a tag is published, the agent install command shown in the UI points at a chart that does not exist, and the published packages start out private
- [ ] Swagger UI assets served locally instead of from a CDN

## 2. Sign-in and tenancy

- [x] OIDC sign-in, verified against Dex
- [x] Development login (`--dev`)
- [~] GitHub OAuth sign-in (written, never run against GitHub)
- [x] Sessions, CSRF protection, logout
- [x] API tokens: list and revoke
- [x] Personal org on first sign-in; create more orgs
- [x] Members and roles (owner, admin, member); last-owner protection
- [x] Tenant isolation in the store and service layers
- [ ] Invites (members are added by login of someone who has signed in)
- [ ] List and revoke browser sessions
- [ ] Instance admin: signup policy (open, allowlist, invite-only), org list
- [x] Postgres row-level security as a second isolation barrier: policies on every tenant table, API requests confined to the organization they name (tested as a superuser and as an ordinary table owner)
- [ ] Row-level security on `orgs` and `memberships` (needs a per-user scope; they are read before a request has an organization)
- [ ] Row-level security on per-user tables (sessions, API tokens)
- [ ] A review end to end under row-level security, by hand and from a webhook
- [ ] Test the startup error for a database user without `CREATEROLE` and no `reagent_tenant` role (written, not exercised)
- [ ] Row-level security with a transaction-mode pooler (the scope is session state today; needs `SET LOCAL` per transaction)
- [x] Per-org concurrency limit enforced
- [x] Org settings: name, concurrency limit, queue timeout (owners)
- [x] Delete an organization, with slug confirmation; a personal org cannot be deleted

## 3. Runners and tunnel

- [x] Create runner in UI or CLI; single-use registration token, one-hour expiry
- [x] Runner self-registers and stores its credential
- [x] Reverse-dialed tunnel over WebSocket; control plane calls the runner
- [x] Online status, heartbeat, reconnect with backoff
- [x] Revoke: deleting a runner drops its tunnel and rejects its credential
- [x] Harness detection on the runner (claude-code, codex, opencode)
- [x] Edit a runner (name, labels, max parallel) in the UI, the API and `faros runner update`
- [ ] Tunnel routing between server replicas (`runner_tunnels`); one replica only until then
- [ ] Run each job in a container on device runners

## 4. Code provider: GitHub App  ← working against real GitHub

Verified on 2026-11-23 against github.com: the instance app was created
through the manifest flow, installed on an organization with one selected
repository, and GitHub's `ping` and `installation` webhooks arrived through
the relay and passed signature verification.

- [x] `CodeProviderService` protos: connections, installations, repositories, deliveries
- [x] Secrets encrypted at rest with an instance key (`--encryption-key`)
- [x] Webhook endpoint `/webhooks/github`: app lookup, signature check, dedupe
- [x] Enable and disable reviews per repo
- [x] UI: GitHub Apps and Repositories pages
- [x] Instance GitHub App through the manifest flow
- [x] Install flow; binding an installation to an org after checking with GitHub that the user can access it
- [x] GitHub authorization at install time, which also covers users who signed in through OIDC
- [x] Repository sync from GitHub
- [x] Webhook relay in Tilt (`make dev-webhook-relay`, through smee.io)
- [~] Webhook handling for uninstall, repository changes and pull requests (verified with signed test deliveries only; no real pull request event yet)
- [~] Org-owned GitHub App (same code path as the instance app, not run)
- [~] GitHub sign-in through the instance app, with no extra configuration (not run)
- [~] Connect an existing GitHub App by pasting its credentials (rejections verified against GitHub; a successful connect of a second real app not run)
- [x] Replace a connected app's private key, client credentials or webhook secret; saving also re-reads its name from GitHub
- [ ] `codeprovider` Go interface (only the GitHub package exists; extract it with the second provider or the review flow)
- [x] Permission, event and webhook URL check on a connected app, and on what each installation has accepted (verified against the dev app)
- [ ] Pagination on repositories and deliveries
- [ ] Store webhook payloads for asynchronous processing

## 5. First review  ← working against real GitHub

Verified on 2026-11-23: two reviews of railgrid/railgrid#1201 ran end to end
on the dev runner, one started by hand and one by a `/review` comment. Each
cloned through the tunnel, took about 70 seconds, and posted a review with an
inline comment and a status check. Not yet seen: a review started by a
`pull_request` webhook (opening or pushing to a pull request).

- [x] Job queue on Postgres (the `runs` table with `SKIP LOCKED`; River not needed)
- [x] Runs, run log and findings tables; `RunService`
- [x] Dispatcher: pick a runner in the org with a free slot (verified with seeded runs)
- [x] `Execute` on the runner: clone, check out the PR head, run the harness (verified against a local repository)
- [x] Claude Code adapter with the findings JSON contract (verified with the real CLI on a tiny repository)
- [x] Harness confined to reading the checkout and read-only git; git token not reachable by it
- [x] Built-in default prompt
- [x] Short-lived read-only clone token per run, limited to one repository
- [x] Post one review with inline comments; findings off the diff go in the summary
- [x] Status check on the commit: queued, in progress, completed
- [x] UI: Runs page with live log and findings
- [~] Review started by a `pull_request` webhook (verified with signed test deliveries only)
- [ ] CLI: `run list|get|logs|retry|cancel`, `review <pr-url>`

## 6. Concurrency and resilience

- [x] One active run per PR; a new push stops it and marks it superseded
- [x] Queued runs for a PR collapse to the latest commit
- [x] `max_parallel` on runners, each run in its own workspace
- [x] Per-org concurrency limit enforced
- [x] Queue reason on the run ("no runner online", "all runners are busy", ...)
- [x] Cancel a run from the UI or API; stops the harness on the runner
- [x] Runner disconnects mid-run: requeue, fail after three attempts
- [x] Fork and draft PRs are not reviewed automatically; a fork PR can be started by hand
- [x] Queue timeout per org: a review that waits too long is given up and its check completed
- [ ] Queue reason shown on the check run
- [ ] Cancel active runs when a pull request is closed
- [ ] `Attach`: resume a run's event stream after a reconnect (a server restart requeues running runs instead)
- [x] `/review` comment starts a review, with the rest of the comment as a note for the reviewer; on a fork PR it is the approval (run once against GitHub on a same-repository PR; the fork case is not run)

## 6a. Follow-ups

Saying something to the reviewer makes it answer: a reply in the thread of
one of its comments that mentions it, or a comment on the conversation that
starts by mentioning it. Written and tested against a fake GitHub and a fake harness
(webhook and polling, the queue, the runner, posting). Nothing of it has run
against real GitHub or a real model yet.

- [~] A reply in the thread of a reviewer's comment, mentioning it, queues a follow-up run (kind `follow_up`), from write access with an app or the connection's list with a GitHub user
- [~] A comment on the conversation that starts with a mention of the reviewer does the same, answered there
- [~] The thread is recognised as the reviewer's through the review a run posted, without stored comment IDs
- [~] Follow-up prompt with a fixed frame: thread, diff hunk, what changed since the reviewed commit
- [~] Runner: `kind` on the assignment, reply-shaped answer, a deep-dive note for follow-ups
- [~] Answer posted where it was asked; a failed follow-up says so there; an empty answer posts nothing
- [~] Follow-ups queued apart from reviews; a newer reply in a thread replaces the answer still in flight
- [~] GitHub users: comments on lines polled next to conversation comments
- [~] UI: follow-ups on the Runs page, with the reply in place of findings
- [ ] A reply answered on real GitHub, through an app's webhook and through a polled GitHub user
- [ ] A follow-up end to end with a real harness, read-only and deep dive
- [ ] Resolve the thread when the reviewer withdraws its comment

## 6b. Pull requests the reviewer opens

Asked to, the reviewer makes a change and opens a pull request with it, then
looks after that pull request until its checks pass. Written and tested
against a fake GitHub and a fake harness. The one thing run for real is the
harness's confinement: Claude Code, given the edit rule the runner passes,
wrote inside the checkout and was refused outside it, also through a symbolic
link (2026-11-27). No pull request has been opened on real GitHub yet.

- [~] A follow-up may edit the checkout; the runner reports what changed without trusting the checkout afterwards (tested with a hostile one)
- [~] Server validates the change and writes the commit through the Git data API; the runner never gets a token that can push
- [~] Pull request stacked on the one it was asked on; base branch for forks and closed pull requests
- [~] `owned_pull_requests`, and a watcher that reads check runs and commit statuses
- [~] Iterations for failed checks (with the end of a GitHub Actions job's log), for the review's errors and warnings, and for people's comments
- [~] Gives up after five unasked iterations, or one that changes nothing; a person's comment starts it again
- [~] Ready is said once; merged and closed pull requests leave the list (seen by the watcher and by the `pull_request` closed webhook)
- [~] App permissions: contents write, actions read, statuses read (manifest and the connection check)
- [~] UI: Follow-ups page (was Pull requests) with phase, attempts and Release
- [~] Follow-ups for after the merge: recorded from the wording when queued and from the harness's answer, started by the watcher when the pull request is merged, done as a pull request on the base branch with the pull request's comments in the prompt; dropped when it is closed unmerged; failed runs left for a retry (tested against the fake GitHub and the store, 2026-12-10)
- [~] Follow-ups added by hand from the UI, with what to do; Drop
- [~] Backports: "backport this to release-0.33 and release-0.34" in a comment, or by hand, records one follow-up per branch, waiting for the merge or started at once; the run checks the target branch out and the runner cherry-picks the pull request's change in (merge commit, squash or rebase merge), leaving conflict markers; the pull request opens against the target branch and is looked after as an owned pull request (tested against the fake GitHub and the store, and the cherry-pick against git, 2026-12-28)
- [ ] One for real: kcp-dev/kcp#4562 asked for one "once this merged" and the run timed out after 19 minutes trying to make the change right away; with the above it should be recorded at once and opened after the merge
- [ ] All of it once against real GitHub: open, a failing check fixed, a comment taken up, ready, merged
- [ ] The existing dev app given the new permissions, and the installation accepting them
- [~] Prow: job logs read through the job's public link on GitHub (Deck's `/log`, or the bucket for logs on Google Cloud Storage), from public addresses only; `tide` not counted as a check; `needs-ok-to-test` shown as what is being waited for (the label case has no test)
- [ ] Prow for real: a failed job's log read from a public Prow, and the bot made a trusted user or `/ok-to-test` given
- [ ] Prow logs kept in S3 after the job's pod is gone (Deck's `/log` no longer has them, and a bucket has no public URL to guess)
- [~] GitHub users without push access: the branch goes to the account's own fork, made when there is none, and the pull request is opened from there (not tried against GitHub: neither forking nor writing a commit in a fork on top of one only the repository reaches; a fine-grained token may not be able to open the pull request)
- [ ] Max attempts as an org setting (five, fixed)
- [ ] Conflicts with the base branch: nothing rebases or merges the base in
- [ ] The `pull_request` closed webhook path under test (the watcher's path is)

## 6c. Digests

Reminders about what needs a person in the repositories they name, mostly
upstream ones read with a personal access token: a pull request or issue
opened, a reply to them, a review asked of them, something of theirs stalled.
The harness phrases them from the person's prompt and the server sends the
message to a webhook on a schedule; see Digests in DESIGN.md. Written on
2026-12-01 and tested against a fake GitHub, a fake harness and a local
webhook; nothing has run against real GitHub or a real model yet.

- [~] `digests`, `digest_items` and `digest_deliveries` tables, row-level security, `runs.kind = 'digest'` with `digest_id` and no repository
- [~] `DigestService`: create, update, delete, list, run now, items, deliveries; repositories as `owner/name` with switches for new pull requests, new issues and unreviewed pull requests, without import; the webhook secret write-only; GitHub user connections only
- [~] Reading: issues and pull requests updated since the cursor, comments and review comments, the open pull requests, and a bounded number of lookups for reviews, checks and a thread's earlier comments; a rate limit records itself and waits for the time GitHub gives
- [~] Events: opened, review requested, mentioned, assigned, replied, pushed, checks failed, changes requested; waiting and stale (no review from anyone) as repeated states with `stale_after` and `remind_every`; `opened` for everything with the new-pull-requests and new-issues switches, `stale` for every pull request with the unreviewed switch; `digest_items` remembers what was said and what the server knows about each pull request
- [~] Prompt with the fixed frame, the person's text, the events as JSON with when each was last said; answer as items keyed to events; unknown keys dropped
- [~] Runner: `JOB_KIND_DIGEST` runs the harness in an empty directory with the digest schema, no checkout, no deep dive
- [~] Scheduler: interval or times of day in a time zone, `next_due_at`, claimed with a lease, one active run per digest, no run when there is nothing to say, cursor moves only after a sent run
- [~] Delivery: signed JSON POST, Slack format, three retries, each attempt recorded
- [~] Webhook URL checked on save and at dial time (https, no private or local addresses, no redirects), `--webhook-allow-private` for self-hosters
- [~] UI: Digests page with the form, what each digest said, its deliveries and its last run; digest runs on the Runs page with the message in place of findings (renders; not clicked through)
- [~] CLI: `faros digest list|run|delete`
- [~] CLI: `faros github list|install`, `faros repo list|enable|disable`, `faros runner create --install|--start` (written against the API; not run against real GitHub)
- [ ] A digest end to end against real GitHub with a personal access token and a Slack webhook
- [ ] Reading through an app's installation token, for repositories an app is installed on
- [ ] ETags on the lists, as polling has
- [ ] Review requests through a team: the login's teams are not known, so only direct requests count
- [~] The dispatcher leaves digest runs to runners from v0.0.16 on, with a queue reason; "Run now" looks in the background; runners show how many runs they have in progress

## 7. Org-owned GitHub Apps

- [~] Register an org's own app through the manifest flow (same code path as the instance app, not run)
- [x] Webhook routing per app, by the app ID header
- [~] GitHub Enterprise Server base URL (in the API, not in the UI, never run)

## 8. Rules, prompts, skills

The API is verified end to end, including the preview against real GitHub. No
review has run with a custom prompt or a skill yet; the two real reviews in
section 5 used the built-in instructions.

- [x] `ConfigService` protos and tables
- [x] Rules: ordered, first enabled match decides; match on repository, base branch and changed paths
- [x] Rule actions: skip, prompt, skills, review drafts, runner labels
- [x] Runner labels honoured by the dispatcher, with a queue reason when no runner has them
- [x] Versioned prompts; every saved text is kept
- [x] Prompt frame fixed by the server: custom text changes what is looked for, not the answer format or the safety rules
- [x] `.faros/review.md` from the base branch appended to the instructions
- [x] Skills: validated bundles, written beside the checkout on the runner and announced to the harness
- [x] Config snapshot stored on each run (rule, prompt name and version, skills, labels, full prompt)
- [x] Preview: which rule decides for a pull request and the exact prompt
- [~] UI: Rules, Prompts, Skills pages (Rules page renders; forms not clicked through)
- [ ] `faros apply -f` with a shared YAML format
- [ ] `.faros/` beyond `review.md`: rules and skills in the repository
- [ ] Instance-level default rules and prompts
- [ ] Rule match on labels and author; harness choice once a second adapter exists
- [ ] Read or restore earlier prompt versions through the API
- [ ] Conflict detection when two admins edit the same rule or prompt

## 9. Agent provider (tenant's cluster)

The agent is an ordinary runner to the control plane, so nothing changed
there. It starts a pod per review, hands the job over inside the cluster and
relays the result. Verified with a fake cluster in tests and by installing the
chart in kind (registers, shows online, survives a restart on its stored
credential). Not yet seen: a real review running in a pod.

- [x] `faros agent`: registers like a runner, credential kept in a Secret, starts a pod per run and deletes it afterwards
- [x] Pod collects its job from the agent with a single-use token over TLS pinned to that agent, and reports back
- [x] Pod lockdown: no service account token, non-root, read-only root filesystem, no capabilities, deadline, optional RuntimeClass
- [x] Failure paths: pod cannot start, pod dies mid-run, run cancelled (pod deleted)
- [x] Runner image with git and the pinned harness (`make image-runner`)
- [x] Helm chart `deploy/agent-chart` with namespaced RBAC and a NetworkPolicy for review pods
- [x] Model key from a Secret in the tenant's cluster (`runner.envFromSecret`), as an alternative to a model credential
- [x] "Create runner" shows the agent install command next to the device command
- [~] Cluster agent in the Tilt setup (`cluster-agent` resource, started by hand; script written, not run end to end)
- [ ] A real review in a pod
- [ ] NetworkPolicy checked on a cluster that enforces it (kind's default network does not)
- [ ] Let the harness run the project's tests in agent pods, now that they are isolated

## 10. Managed provider (the service's cluster)

- [x] Model credentials: stored encrypted, write-only API, rotate, one default per org
- [x] Model credentials used by the org's own runners today: chosen by rule or org default, sent for the duration of a run, scrubbed from everything the runner sends back (tested with a fake harness; not run against a real endpoint)
- [ ] Test a credential before saving (deliberately not done from the server; needs a probe through a runner)
- [ ] `faros proxy`: per-run token in, org credential attached on the way out
- [ ] Sandboxed runtime, dedicated node pool, namespace per org
- [ ] Egress limited to code provider, proxy and control plane
- [ ] Per-org compute limits and free-tier budget; usage table
- [~] UI: Model credentials and Settings pages (both render; forms not clicked through)

## 11. Later

- [ ] Codex and OpenCode adapters
- [~] Onboarding in one command: `faros setup` signs in, makes the machine a runner, installs the shared app, turns reviews on; idempotent (not yet run end to end against real GitHub)
- [ ] CLI tokens in the OS keychain
- [ ] Second code provider (GitLab or Gitea)
- [x] Hosted service: app.faros.sh, the CLI's default `--server`

## Open decisions

- CI goes live once the railgrid-prow GitHub App is installed on the
  faros-dev organization and the Prow config in railgrid/ops lists
  faros-dev/faros.
- Free tier of the managed provider: what it allows, given the service pays
  for that compute.
- Which model credential kinds come after Anthropic-compatible endpoints (Bedrock, Vertex, OpenAI-compatible for other harnesses).
- Skills stored in the database, referenced from git, or both.
- Whether device runners must isolate each job in a container.
- Tunnel library: keep the in-repo implementation or reuse kedge's.
- Webhook reachability for self-hosters without a public URL.
