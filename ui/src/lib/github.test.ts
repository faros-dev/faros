import assert from "node:assert/strict";
import { test } from "node:test";
import { normalizeRepositoryLine, parseItemRef, resolvePullRequest, reviewsOff } from "./github.ts";

test("parseItemRef reads links and short forms", () => {
  assert.deepEqual(parseItemRef("https://github.com/kcp-dev/kcp/pull/4655"), {
    repository: "kcp-dev/kcp",
    origin: "https://github.com",
    kind: "pull",
    number: 4655,
  });
  assert.equal(parseItemRef("https://github.com/kcp-dev/kcp/pull/4655/files#diff-x")?.number, 4655);
  assert.equal(parseItemRef("github.com/kcp-dev/kcp/pull/4655")?.origin, "https://github.com");
  assert.equal(parseItemRef("https://github.com/kcp-dev/kcp/issues/12")?.kind, "issue");
  assert.equal(parseItemRef("https://ghe.acme.io/a/b.git")?.repository, "a/b");
  assert.deepEqual(parseItemRef("kcp-dev/kcp#4655"), { repository: "kcp-dev/kcp", number: 4655 });
  assert.deepEqual(parseItemRef("#42"), { number: 42 });
  assert.equal(parseItemRef("foo bar"), undefined);
  assert.equal(parseItemRef("https://github.com/kcp-dev"), undefined);
});

test("parseItemRef rejects GitHub pages that are not repositories", () => {
  assert.equal(parseItemRef("https://github.com/orgs/acme/repositories"), undefined);
  assert.equal(parseItemRef("https://github.com/users/alice/projects/1"), undefined);
  assert.equal(parseItemRef("https://github.com/settings/tokens"), undefined);
});

test("normalizeRepositoryLine turns a link into owner/name and keeps the options", () => {
  assert.equal(normalizeRepositoryLine("https://github.com/a/b: new prs"), "a/b: new prs");
  assert.equal(normalizeRepositoryLine("https://github.com/a/b:new prs"), "a/b:new prs");
  assert.equal(normalizeRepositoryLine("github.com/a/b/pull/1:new prs"), "a/b:new prs");
  assert.equal(normalizeRepositoryLine("https://ghe.acme.io:8443/a/b: all"), "a/b: all");
  assert.equal(normalizeRepositoryLine("  github.com/x/y"), "  x/y");
  assert.equal(normalizeRepositoryLine("acme/*"), "acme/*");
  assert.equal(normalizeRepositoryLine("a/b: all"), "a/b: all");
  assert.equal(normalizeRepositoryLine("https://github.com/orgs/acme/repositories"), "https://github.com/orgs/acme/repositories");
});

const ghe = { id: "1", fullName: "acme/api", htmlUrl: "https://ghe.acme.io/acme/api", enabled: true };
const dotcom = { id: "2", fullName: "kcp-dev/kcp", htmlUrl: "https://github.com/kcp-dev/kcp", enabled: false };

test("resolvePullRequest finds the repository by name and host", () => {
  assert.deepEqual(resolvePullRequest("https://ghe.acme.io/acme/api/pull/7", [ghe, dotcom]).target, {
    repositoryId: "1",
    fullName: "acme/api",
    number: 7,
  });
  assert.equal(resolvePullRequest("acme/api#7", [ghe, dotcom]).target?.repositoryId, "1");
});

test("resolvePullRequest does not take a same-named repository on another host", () => {
  const r = resolvePullRequest("https://github.com/acme/api/pull/7", [ghe]);
  assert.equal(r.target, undefined);
  assert.match(r.problem ?? "", /not one of this organization's repositories/);
});

test("resolvePullRequest explains what it cannot use", () => {
  assert.match(resolvePullRequest("https://github.com/kcp-dev/kcp/issues/1", [dotcom]).problem ?? "", /issue/);
  assert.match(resolvePullRequest("kcp-dev/kcp", [dotcom]).problem ?? "", /number/);
  assert.match(resolvePullRequest("kcp-dev/kcp#1", [dotcom], reviewsOff).problem ?? "", /Reviews are off/);
  assert.equal(resolvePullRequest("42", [ghe, dotcom], reviewsOff).target?.repositoryId, "1");
  assert.match(resolvePullRequest("42", [ghe, dotcom]).problem ?? "", /Which repository/);
});
