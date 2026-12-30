<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/images/hero-dark.svg">
  <img alt="faros: code review by your own coding harness, on your own model" src="docs/images/hero-light.svg">
</picture>

# faros

A code review bot where the reviewer is your own coding harness (Claude Code,
Codex, OpenCode) running against a real checkout of the pull request, on your
own model. See [DESIGN.md](DESIGN.md) for the design and what is built so far,
and [DEVELOPERS.md](DEVELOPERS.md) to run and work on it.

Faros was called reagent until December 2026. Coming from it: the binary,
CLI and environment variables are now `faros` and `FAROS_*`, the images and
charts are under `ghcr.io/faros-dev`, and a runner keeps its state in a new
directory, so each runner is created again and installed with
`faros runner install`. A repository's `.reagent/review.md` is still read when
it has no `.faros/review.md`, and the database keeps its names, so an existing
database works unchanged.

## How it works

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/images/architecture-dark.svg">
  <img alt="The faros server between GitHub and the runners: webhooks in, reviews out, runners and cluster agents dialing out to it, Postgres behind it" src="docs/images/architecture-light.svg">
</picture>

The server takes GitHub's webhooks, decides how each pull request is
reviewed, and hands the review to a runner in the same organization. A runner
is a machine you own, or a cluster agent that starts a pod per review. It
checks out the pull request and runs the harness on your model. The server
posts what comes back. Runners dial out to the server, so they need no inbound
port, and the server never calls a model itself.

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/images/review-lifecycle-dark.svg">
  <img alt="A review in six steps: pull request, webhook, rule, dispatch, harness, posted review; a reply that mentions the reviewer loops back as a follow-up" src="docs/images/review-lifecycle-light.svg">
</picture>

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/images/features-dark.svg">
  <img alt="What faros does: reviews, follow-ups, opening pull requests, deep dive, digests and per-repository rules" src="docs/images/features-light.svg">
</picture>

## Set up in one command

On the machine that will run reviews, which needs `git` and a logged-in
harness such as `claude`:

```sh
curl -fsSL https://app.faros.sh/install.sh | sh && ~/.local/bin/faros setup
```

`faros setup` is the **Get started** page as a command. It signs you in
through the browser, makes the machine a runner and installs it as a service,
opens GitHub to install the shared app on the account that owns your
repositories, and turns reviews on for them. It only does what is not done
yet, so run it again at any time to see where things stand. `--org` picks or
creates an organization, `--repo owner/name` and `--all-repos` choose what is
reviewed without a prompt, `--foreground` runs the runner in the terminal
instead of a service, and `--no-runner` sets up everything but this machine.
Against your own server, add `--server`; the UI shows the full line on
**Get started**.

The choices made with flags are remembered in `~/.config/faros/config.yaml`
under the server's context, so a plain `faros setup` later repeats them: it
signs in with the stored token, checks that the runner is registered and that
the server sees it online, brings it up (in the terminal when `--foreground`
was remembered, otherwise as the installed service) and keeps reviews on for
the same repositories. A flag given again replaces what was stored. The model
key is not kept in the file; the server holds it as the organization's
default credential.

## Run it as a single binary

Needs Go, Node and a Postgres database.

```sh
make build            # builds the UI and bin/faros
make dev-postgres     # Postgres in Docker on 127.0.0.1:5433
make dev-server       # server with the development login on http://localhost:8080
```

Open http://localhost:8080, sign in with any name, create a runner, and run the
command the UI shows:

```sh
bin/faros runner start --server http://localhost:8080 --token rgr_...
```

A new organization opens on **Get started**, which walks through the four
steps to a first review (runner, GitHub App, repositories, pull request) and
checks each one off as it is done.

To keep a runner going without a terminal, install it as a service instead:

```sh
bin/faros runner install --server http://localhost:8080 --token rgr_...
```

This registers the runner and installs a service of the current user that
runs it: a launchd agent on macOS, a systemd user unit on Linux. No root is
needed. The service runs the binary from where it is and with the `PATH` of
the shell you ran the command in, so it finds the same `claude` and `git`;
environment variables such as `ANTHROPIC_API_KEY` are not carried over, so
use the harness's own login or a model credential. The command prints where
the log is. `bin/faros runner uninstall` removes the service and leaves the
runner registered.

A machine that only runs reviews does not need this repository. A server
started from the published image hands out the `faros` binary itself, for
Linux and macOS on amd64 and arm64, and the UI shows the command next to the
runner's token:

```sh
curl -fsSL https://faros.example.com/install.sh | sh
```

It downloads the binary of the server's own version from the server, checks
it against the server's checksum and puts it in `~/.local/bin` (or
`FAROS_INSTALL_DIR`), without root. Run it again to upgrade. A server built
from source has no binaries to hand out unless you build them with
`make downloads` and start it with `--downloads-dir build/downloads`.

When a runner shows as offline, `bin/faros runner status` on its machine
says whether it is registered, whether the service is running and what the
end of its log means. The Runners page lists the same checks by hand.

The database user must own its database. On first start the server creates a
second role, `reagent_tenant`, which API requests run as so that Postgres
itself keeps organizations apart. That needs the `CREATEROLE` privilege; if
the user does not have it, the server stops with the two statements for a
database administrator to run once. Connect directly or through a pooler in
session mode, not transaction mode.

The development login (`--dev`) accepts any name without a password. For real
use, configure sign-in through GitHub or any OpenID Connect issuer (Dex,
Keycloak, Okta); `bin/faros server --help` lists every flag and its
environment variable. The OIDC redirect URI to register is
`<external-url>/auth/oidc/callback`, and the GitHub one is
`<external-url>/auth/github/callback`.

To see the whole instance rather than one organization, name yourself an
admin user when starting the server: `--admin-users mjudeikis` (or
`FAROS_ADMIN_USERS`, or `adminUsers` in the chart; several are comma
separated). Those users get an **Instance** section in the UI with every
user, organization and repository, runner counts, and how much is run and
fails. The pages are read-only, and nobody else can open them: being an
organization owner, or the first user to sign in, does not grant it. Admin
users are instance administrators as well: they can set up, replace and
remove the GitHub App shared by the whole instance, which otherwise only
the first user to sign in can.

A bare name is a login, the name a user has on this instance, which is one
account whatever its case. With GitHub as the only sign-in it is the GitHub
login. With more than one provider enabled it is whichever account signed in
first under that name, so name the admin by provider instead,
`--admin-users github:mjudeikis` or `oidc:mangirdas`: that admits the account
the provider knows by the name, and only that one, whatever login it got
here. Never combine admin users with `--dev`, where anyone can sign in under
any name.

## Run reviews in your own cluster

A cluster agent is a runner that reviews each pull request in a pod of its
own instead of on a machine. Create a runner in the UI, copy the "Install as a
cluster agent" command it shows, and run it against your cluster:

```sh
helm upgrade --install faros-agent deploy/agent-chart \
  --namespace faros-agent --create-namespace \
  --set server=https://your-faros-server \
  --set registrationToken=rgr_...
```

The agent dials out to the server and needs no inbound access. Review pods
have no model login of their own, so either add a model credential in the UI
or keep the key in the cluster: create a Secret with `ANTHROPIC_API_KEY` in
the agent's namespace and set `runner.envFromSecret` to its name. The chart's
`values.yaml` documents pod resources, a sandboxed runtime class and what
review pods may reach on the network.

## Run it on Kubernetes with Tilt

Needs Docker, kind, Tilt, Helm, Go, Node and jq.

```sh
make tilt-up
```

This creates a kind cluster named `faros` with its own kubeconfig in
`.tilt-dev/` (your current kube context is not changed), deploys the Helm chart
with an in-cluster Postgres, forwards the server to http://localhost:8080 and
starts a runner on your machine. Sign in with "Dex (test users)" as
`alice@example.com` or `bob@example.com`, password `password`, or with the
development login. Go and UI changes are rebuilt and synced into
the running pod. `make kind-down` deletes the cluster.

## Connect GitHub

1. Optional, for webhooks on a local setup: `make dev-webhook-relay` creates a
   public relay channel on smee.io and Tilt starts forwarding it. Do this
   before creating the app. Payloads pass through smee.io, so use test
   repositories. Without it everything works except that pull requests do not
   reach the server.
2. Open **GitHub Apps** in the UI and choose **Create GitHub App**. GitHub asks
   you to confirm and sends you back. The app is created public, so it can be
   installed on any account, including an organization when the app itself
   lives under your personal account. Installing it somewhere gives nobody
   reviews: an installation is used only after an admin here, whose GitHub
   account can access it, connects it to their organization.
3. Choose **Install on GitHub**, pick an account and repositories. You land on
   **Repositories** with them listed.
4. Open or update a pull request. The delivery shows under **Recent
   deliveries** on the GitHub Apps page, and a run appears under **Runs** with
   a live log. When it finishes, the review is on the pull request.

To review only when asked, turn **Auto review** off for the repository. Pull
requests are then reviewed when someone with write access comments `/review`,
or from **Review a pull request** on **Runs**.

A review needs an online runner in the same organization, on a machine where
`claude` works. The harness may read the checkout and run read-only git
commands; it runs the project's code only where deep dive is on (below). It
may not read where credentials usually live (`~/.ssh`, `~/.aws`, the cloud and
GitHub CLI configurations, `~/.claude`, Documents, Desktop, Downloads and the
like), whatever your own Claude Code settings allow, and the runner's log
names any file it reached outside the checkout. Draft pull requests and pull
requests from forks are not reviewed automatically; use **Review a pull
request** on the Runs page to start one by hand, or comment `/review`. For
forks of people you trust, list their GitHub logins under **Trusted fork
authors** in the organization's settings: a pull request from their own fork,
opened and pushed by them, is then reviewed like one from the repository
itself. The accounts are looked up when you save, so a typo is refused, and
they stay trusted if they rename their login.

### Digests

A digest replaces GitHub's notifications: on a schedule it tells you what
needs you in the repositories you name, in one message. It visits them
itself through the API; nothing has to be watched on GitHub. Open **Digests**,
pick the personal access token to read GitHub with (connect one under
**GitHub Apps** first; it works for upstream repositories where no app is
installed), list the repositories, and write a prompt for what to hear about
and how. Every repository tells about what involves you: a pull request you
were asked to review, a mention, a reply in a thread you are in, your own
pull request with changes requested or a failed check. For a repository you
maintain, add what else to hear about after a colon: `owner/name: new prs,
new issues, unreviewed prs`, for everything anyone opens there and for pull
requests nobody has reviewed in four days. Things that happened are told
once; what is still waiting on you, or still unreviewed, is said again once
a day.

The message is written by the reviewer on one of your runners, from your
prompt, and sent to a webhook as signed JSON, in the shape Slack and
Mattermost incoming webhooks take, or as a Discord message. Without a webhook it is shown on the
Digests page and under Runs. A webhook must be an https address on the
public internet; start the server with `--webhook-allow-private` to send to
a relay on your own network.

### Deep dive

By default the reviewer only reads the code. Edit a runner on the **Runners**
page and switch on **Deep dive**, and on that runner it also builds the pull
request, runs the tests that cover the change, writes throwaway tests to
confirm what it suspects, and looks for code that duplicates what the
repository already has. It works out how to build from the repository, in any
language, and starts its summary with what it verified.

This runs the pull request's code on the runner's machine, so every command
the reviewer starts runs in the harness's sandbox (Seatbelt on macOS,
bubblewrap and socat on Linux):

- it writes only inside the checkout, a package cache of the runner's own, and
  the temporary directory;
- it cannot read the usual homes of credentials (`~/.ssh`, `~/.aws`,
  `~/.kube`, keychains, the harness's own login) or the runner's registration;
- it reaches only package registries on the network;
- it does not see the model credentials or any other token in the runner's
  environment.

The review fails instead of running unconfined when the sandbox cannot start.
What a command can read is limited by a list of known places, not to the
checkout alone, so keep deep dive for machines and repositories you are
comfortable with. Docker, databases and other services are not available to
the tests.

### Upgrade a runner

The Runners page marks a runner whose faros is older than the server's and
shows the command for it. On the runner's machine:

```sh
curl -fsSL https://faros.example.com/install.sh | sh && ~/.local/bin/faros runner restart
```

`runner restart` points the service installed by `runner install` (launchd on
macOS, systemd on Linux) at the binary it is run from and restarts it, keeping
its state directory. Where no service is installed it changes nothing and says
how to restart a runner that was started by hand. A cluster agent is upgraded
with `helm upgrade ... --reuse-values`.

### Use an app you already have

Choose **Connect existing app** instead of creating one. The form lists what
the app must be set to on GitHub (callback URL, webhook URL, permissions and
events) and takes its app ID, private key, client ID and secret, and webhook
secret. The server signs in to GitHub as the app before storing anything, so
a wrong key or secret is refused on the spot. **Edit credentials** on a
connected app replaces any of them after a rotation.

Every connected app shows whether it has the permissions and events reviews
need, checked live against GitHub, including accounts that have not yet
accepted a permission the app gained after they installed it.

Outside development, set `--encryption-key` (`openssl rand -base64 32`) before
connecting an app; it seals the app's private key in the database.

## Control what gets reviewed

- **Rules** are tried top to bottom; the first enabled rule that matches a pull
  request decides. A rule matches on repository, target branch and changed
  paths, and either skips the pull request or reviews it with a chosen prompt,
  skills and runner labels. With no matching rule, the built-in instructions
  apply.
- **Prompts** say what the reviewer should look for. How it reads the diff and
  the format of its answer are fixed and cannot be changed from a prompt.
- **Skills** are reference files (coding standards, checklists) the reviewer
  can read during a review. Attach them to rules.
- A repository can add its own instructions in `.faros/review.md` on its
  default branch. They are read from the base branch, never from the pull
  request.

- **Model credentials** decide which model account reviews run on. Without
  one, each runner uses whatever its machine is logged in to. With one, the
  organization supplies the endpoint and key, and its runners use that for the
  duration of a review. The organization's default applies unless the runner
  that takes the review names a credential, and a rule's credential beats
  both. The key is an Anthropic API key, a gateway's
  bearer token, or a Claude subscription token from `claude setup-token`.
- **Settings** hold the organization's name, how many reviews run at once and
  how long a review may wait for a runner.

The **Preview** on the Rules page shows, for any pull request, which rule
decides and the exact prompt, without starting a review.

### Review repositories where you cannot install an app

A GitHub App reviews only where someone installed it. For other repositories,
such as an open source project you contribute to, faros can review as an
ordinary GitHub account instead:

1. On **GitHub Apps** choose **Connect a GitHub account** and paste a personal
   access token of the account: a classic token with the `public_repo` scope,
   or `repo` to include private repositories the account can see. Your own
   account works. A separate one made for the purpose (GitHub calls it a
   machine user and allows one per person) is better: its reviews are visibly
   not written by you, and its token reaches nothing else of yours.
2. Name the GitHub logins that may ask it for reviews. The account itself
   always may. Optionally name labels, such as `ai-review`, that start a review
   too.
3. On **Repositories** add each repository by `owner/name` or by pasting a
   URL, for instance that of a pull request. GitHub does not list what an
   account may review, so there is nothing to sync.

GitHub sends no webhooks for these repositories, so nothing is reviewed on its
own. A review starts when one of the named people comments `/review` or
`@<account> review` on a pull request, or from **Review a pull request** on
the Runs page, or when one of them puts one of the labels you named on a pull
request. Each time the label is applied starts one review; later pushes do not,
so remove it and apply it again, or comment `/review`, for another. Labels
applied before you named them do nothing. Where a bot applies labels for people,
as Prow does on `/label`, GitHub reports the bot: name it among the logins, and
anyone who can use it can start a review. The same people can reply to the reviewer's comments, mentioning the
account, to [ask about them](#ask-the-reviewer-about-one-of-its-comments). Reviews are posted as the account, without a status check,
since only apps can set one.

Comments are read once a minute unless the account's **Edit** form says
otherwise. Each repository with new comments costs one or two requests per check
against the token's rate limit, which the account shares with everything else
that uses it. With labels named, each repository whose issues or pull requests
changed costs at least one more. When GitHub rate limits the token, faros waits until the limit
lifts and then checks half as often, each time it happens. The account's card
says so and offers the interval it arrived at as the new setting.

Mind whose repository it is: many projects have rules about automated or
AI-written reviews, and what is posted goes out under the account's name.

### Ask for a review in a comment

Comment on a pull request, on the conversation or on a line of the diff:

```
/review look at the retry path again, I reworked the locking
```

The comment must start with `/review`. Anything after it is passed to the
reviewer as a note for that one review; it can direct the review but not change
its rules or answer format. Only people with write access to the repository can
start a review this way, and the comment gets an 👀 reaction when the review is
queued. A review asked for like this also runs on drafts, on pull requests from
forks, and when a rule would skip the pull request. It replaces a review of the
same pull request that is still queued or running.

### Ask the reviewer about one of its comments

Reply to a comment the reviewer left on a line, in that comment's thread,
mentioning the reviewer:

```
@faros-dev load() never returns nil, see its doc comment. Is this still a problem?
```

The reviewer answers in the same thread. It checks out the pull request as it
is now, reads the whole thread and checks before it answers: it withdraws a
comment that turns out to be wrong, confirms a fix or says what is left, and
explains or shows the code when asked how. On a runner with deep dive switched
on it can also build and run things to settle the question. Reply again,
mentioning it, to go on; each answer sees everything said before it.

- Only a reply that mentions the reviewer is for it; the mention can be
  anywhere in the reply (`I think @faros-dev is wrong here`), but not in a
  quoted line or in code. Replies between people in its thread are left alone.
- The same people who can ask for a review can ask: those with write access
  to the repository, or with a GitHub account, the logins named on it. Replies
  from anyone else are part of what the reviewer reads but do not start it.
- The reply gets an 👀 reaction when the answer is queued. If the answer cannot
  be produced, the thread says so.
- Only comments on lines can be replied to this way. Findings listed in the
  review's summary have no thread.
- Each answer is a run on the Runs page, of the kind follow-up, with its log.
  It does not replace or wait for a review of the same pull request. A second
  reply in a thread replaces an answer to the first that has not been posted.

The reviewer can also be addressed on the pull request's conversation, by a
comment that starts with a mention of it: the app's name (`@faros-dev why
was this flagged?`), or the account's login with a GitHub user. It answers
there. This is how to ask about findings that are only in the summary. The
mention may follow lines of slash commands for other bots, such as Prow's
`/ok-to-test`.

A new comment on a line that starts with a mention of the reviewer asks it
about that line (`@faros-dev is this copied from the chart?`). It answers in
that comment's thread, and the pull request need not have been reviewed.
The same goes for a reply in a thread someone else started: one that starts
with a mention of the reviewer (`@faros-dev please open a follow-up pull
request for this`) is answered in that thread, with the thread as context.

A comment can point the reviewer at a thread by linking to it (`@faros-dev
about https://github.com/org/repo/pull/12#discussion_r34, open a follow-up`).
The reviewer is given that thread, as long as it is on the same pull request.

### Ask the reviewer to open a pull request

Ask in either place, in your own words:

```
@faros-dev can you open a follow-up PR for this?
```

The reviewer makes the change and opens a pull request with it, then says so
where it was asked. The new pull request is stacked on the one it was asked
on: it targets that pull request's branch and shows only the fix, and GitHub
moves it to the base branch when the first one merges. When the first one is
already merged or closed, the new one targets the base branch.

When the first one is open and comes from a fork, its branch cannot take a
pull request, and one opened from its head into the base branch would carry
all of its commits. So the change waits for the merge, however it was asked
for, as in [Ask for it after the merge](#ask-for-it-after-the-merge).

The pull request is the reviewer's own, and it looks after it until someone
merges or closes it. The **Follow-ups** page lists them while they are
open:

- When a check on it fails, the reviewer reads the failure and pushes a fix.
  It reads check runs and commit statuses, so GitHub Actions and Prow both
  count, and it reads the end of the failed job's log: from GitHub for
  GitHub Actions, and for Prow from where the job's link on GitHub leads,
  when that is public (below).
- Every commit it pushes is reviewed like any pull request, and it fixes what
  that review marks as an error or a warning.
- A comment on a line of it, or one on the conversation that starts with a
  mention of the reviewer, from someone who may ask, is taken as a request for
  a change.
- When it conflicts with its base branch, or someone asks it to rebase
  ("@review-bot please rebase"), it brings it up to date: it takes the head of
  the base branch, applies the pull request's changes on top, resolves the
  conflicts, and replaces the branch with one commit. Runners need this
  release or later for that; an older runner's attempt is refused rather
  than pushed.
- When the checks pass and the review has nothing to fix, it says the pull
  request is ready. Merging is for a person.
- After five iterations nobody asked for it stops and says what is still
  failing. So does an iteration that finds nothing it could change. A
  person's comment starts it again, with the count back at zero.
- **Release** on the page tells the reviewer to stop looking after one. The
  pull request stays open on GitHub.

### Ask for it after the merge

Ask for the change once the pull request is merged, and the reviewer waits
for that:

```
@faros-dev once this merges, open a follow-up PR that tightens the validation
of the cluster path.
```

It writes down what is to be done and replies that it will open the pull
request once this one is merged. From then on the request is on the
**Follow-ups** page, waiting. When the pull request is merged, the reviewer
makes the change on the base branch, with the pull request's comments in
front of it, opens a pull request from it and looks after that one as above.
If the pull request is closed without being merged, it says so and drops the
request. **Drop** on the page tells it not to do one.

A follow-up can also be added on the page with **Add**: pick the repository
and the pull request, and say what to do once it merges, in your own words
("open a follow-up PR for alice's comments"). A pull request that is merged
already is taken up at once. So is one that was closed without being merged:
the change is made on its base branch, with the closed pull request's commits
at hand, so you can ask for its work to be brought over ("open a pull request
with the retry loop from this one"). The same goes for asking the reviewer
in a comment on a pull request that is merged or closed: it answers on the
base branch as it is now, so a follow-up pull request it opens holds only the
new change. When the run that does a follow-up fails, the
page says so; retry the run from the Runs page to have it taken up again.

### Ask for a backport

Ask for the change on another branch, naming the branches:

```
@faros-dev backport this to release-0.33 and release-0.34
```

"Cherry-pick to" works too, and the branch names may be in backticks. On a
pull request that is open, the reviewer replies that it will backport once
the pull request is merged, and one request per branch goes on the
**Follow-ups** page, waiting. On a pull request that is merged, it starts
at once. Either way, when the pull request is merged, the reviewer checks
out the head of each branch, cherry-picks the pull request's change onto it
(the whole change, however the pull request was merged: as a merge commit,
a squash or a rebase), resolves the conflicts and adapts the change to what
the branch has, and opens a pull request against that branch, titled
`[release-0.33] ...`. It looks after that pull request as above, and says
where it was asked what it did and how the backport differs from the
original. When the change turns out to be on the branch already, or cannot
be backported as it is, it says so instead of opening one.

A branch that does not exist, or the branch the pull request itself targets,
is answered with that, and nothing is queued for it. A question about a
backport ("why did the backport to release-0.33 conflict?") is answered as a
question, and a sentence that says not to ("don't backport this to
release-0.33"), or that it was done already, asks for nothing. When the
comment asks for something else as well ("backport to release-0.33, and fix
the nil check in foo.go first"), the reviewer answers that part as any
comment, knowing the backport is taken care of. A backport can also be added on the Follow-ups page with **Add**,
with the same words; one that names several branches adds one per branch.
Runners need this release or later to backport; an older runner's attempt is
refused rather than opened.

#### Track follow-ups as issues

Turn **Follow-up issues** on for a repository on the Repositories page, and
each follow-up that waits for a merge there is also an issue in that
repository, opened by the reviewer:

- It is opened once the reviewer has written down what is to be done, or when
  the follow-up is added on the page. The reply on the pull request links to
  it.
- A comment on the issue that mentions the reviewer, from someone who may
  ask, adds to what is to be done while it waits.
- Closing the issue drops the follow-up, and the reviewer says so on the pull
  request.
- The pull request the reviewer opens for it says `Fixes #<issue>`, and the
  reviewer closes the issue when that pull request is merged or closed, on
  any branch. A follow-up done without a pull request, or dropped, closes the
  issue with a comment saying why. One whose run fails says so on the issue
  and leaves it open, since retrying the run takes it up again.

It is off by default: the issues are opened in the repository itself. If
they cannot be opened there (issues turned off, or no access), the follow-up
goes on without one and the Follow-ups page says why. The GitHub App already
has **issues: write**.

What to know before relying on it:

- The GitHub App needs more than a review does: **contents: write** to push,
  **actions: read** for logs, **statuses: read** for commit statuses. An app
  created before this has to be given them on GitHub, and whoever installed
  it has to accept the change. The GitHub Apps page shows what is missing.
- Runners still never get a token that can push. The reviewer edits files in
  a checkout on the runner; the server writes the commit through GitHub's
  API. Without deep dive the reviewer cannot build or test its change, so
  the pull request's checks are the first to run it.
- It does not change anything under `.github/workflows`, and a change larger
  than 300 files or 3 MB is refused.
- Whether CI runs on a pull request opened by the app is up to the CI. Prow
  wants `/ok-to-test` from a member for an author it does not know; until
  then the Follow-ups page says that is what it is waiting for. Adding the
  app's bot to Prow's trusted users avoids it.

#### Prow

Prow's `tide` status is not treated as a check: it is pending until someone
approves.

For a failed Prow job the reviewer is given the end of the job's log. The
link the job has on GitHub is taken to be public, as it is for open source
projects, and the log is read from where it leads: Deck's `/log` for the job,
or `build-log.txt` in the bucket when the logs are on Google Cloud Storage.
Nothing needs setting up. The server reads only over https and only from
addresses on the public internet, so a link cannot make it read from its own
network.

A Prow behind a login does not serve the log this way. The reviewer is then
given the job's name and what Prow said about it, and has to find the failure
from the code, which a runner with deep dive does by running what the job
runs. Deck serves a log while the job's pod exists, about a day by default;
the reviewer asks within a minute of the failure.
- A GitHub user that may not push to the repository pushes to its own fork
  of it, which is made when there is none, and opens the pull request from
  there. The repository has to allow forking, and the account's token has to
  be able to fork and to write to its own repositories. A GitHub App has no
  account to fork into, so it has to be able to push to the repository.

## CLI

```sh
bin/faros setup --server http://localhost:8080         # everything below, in one go
bin/faros login --server http://localhost:8080
bin/faros whoami
bin/faros runner create my-laptop                      # prints the start command for another machine
bin/faros runner create my-laptop --install            # or makes this machine the runner
bin/faros runner list
bin/faros runner update my-laptop --max-parallel 2 --label linux --label gpu
bin/faros github list                                  # the apps and accounts reviews go through
bin/faros github install                               # install the shared app on your repositories
bin/faros repo list
bin/faros repo enable acme/api                         # or --all
```

Without `--server`, the CLI talks to the hosted instance at
https://app.faros.sh.

## Development

[DEVELOPERS.md](DEVELOPERS.md) covers the three ways to run it locally, the
code layout, changing the API or the database, and what CI checks. In short:
run `make verify` before opening a pull request; it is exactly what CI (Prow,
[hack/ci/prow/README.md](hack/ci/prow/README.md)) runs.

To release, push a version tag (`git tag v0.1.0 && git push origin v0.1.0`).
The `publish` workflow builds both images for amd64 and arm64 and pushes them
to `ghcr.io/faros-dev/faros` and `ghcr.io/faros-dev/faros-runner` under that
tag, then publishes both charts to `oci://ghcr.io/faros-dev/charts` as version
`0.1.0`, set to install those images. It also attaches the binary for Linux
and macOS to the tag's GitHub release, built by GoReleaser
(`.goreleaser.yaml`). The server image carries the same four binaries for
`/install.sh`, so installing a runner needs no access to this repository.

The API is defined in `api/proto/faros/v1`. REST and the Swagger spec are
generated from it; Swagger UI is served at `/swagger`.
