#!/usr/bin/env python3
"""Draws the diagrams in README.md and DEVELOPERS.md: `make diagrams`.

Each diagram is written twice into docs/images/, as <name>-light.svg and
<name>-dark.svg, in the colours of the web UI (ui/src/styles.css). The
Markdown picks one with <picture> and prefers-color-scheme, so a diagram
follows the reader's GitHub theme.

Standard library only. The SVGs use system fonts: GitHub serves them as
images, which cannot load web fonts. Keep labels short; text is not measured,
only estimated.
"""

import os
import sys
from xml.sax.saxutils import escape

THEMES = {
    "light": {
        "bg": "#f2f1ec",
        "surface": "#ffffff",
        "surface2": "#e9e7e0",
        "border": "#d8d5cb",
        "strong": "#a9a597",
        "text": "#0f1d2b",
        "muted": "#56616e",
        "accent": "#0c5a73",
        "accent_soft": "#dcebef",
        "beam": "#d18a00",
        "beam_soft": "#f7e7c4",
        "ok": "#1e7a46",
        "tower": "#0f1d2b",
    },
    "dark": {
        "bg": "#0a1420",
        "surface": "#101c2b",
        "surface2": "#172637",
        "border": "#22344a",
        "strong": "#3d5572",
        "text": "#e6edf3",
        "muted": "#93a3b5",
        "accent": "#6cc4d8",
        "accent_soft": "#113444",
        "beam": "#ffc24a",
        "beam_soft": "#3a2e12",
        "ok": "#6fd39a",
        "tower": "#e6edf3",
    },
}

SANS = "-apple-system, BlinkMacSystemFont, 'Segoe UI', 'Helvetica Neue', Arial, sans-serif"
MONO = "ui-monospace, SFMono-Regular, 'SF Mono', Menlo, Consolas, monospace"


class Svg:
    def __init__(self, w, h, t, title):
        self.w, self.h, self.t = w, h, THEMES[t]
        self.parts = []
        self.title = title

    def add(self, s):
        self.parts.append(s)

    def render(self):
        t = self.t
        head = (
            f'<svg xmlns="http://www.w3.org/2000/svg" width="{self.w}" height="{self.h}" '
            f'viewBox="0 0 {self.w} {self.h}" role="img" aria-label="{escape(self.title)}">'
            f"<title>{escape(self.title)}</title>"
            "<defs>"
            f'<marker id="arrow" viewBox="0 0 10 10" refX="9" refY="5" markerWidth="7" markerHeight="7" orient="auto-start-reverse">'
            f'<path d="M0 0 10 5 0 10z" fill="{t["strong"]}"/></marker>'
            f'<marker id="arrow-accent" viewBox="0 0 10 10" refX="9" refY="5" markerWidth="7" markerHeight="7" orient="auto-start-reverse">'
            f'<path d="M0 0 10 5 0 10z" fill="{t["accent"]}"/></marker>'
            f'<marker id="arrow-beam" viewBox="0 0 10 10" refX="9" refY="5" markerWidth="7" markerHeight="7" orient="auto-start-reverse">'
            f'<path d="M0 0 10 5 0 10z" fill="{t["beam"]}"/></marker>'
            "</defs>"
            f'<rect width="{self.w}" height="{self.h}" rx="14" fill="{t["bg"]}"/>'
        )
        return head + "".join(self.parts) + "</svg>\n"

    # ---- primitives ----

    def text(self, x, y, s, size=14, weight=400, color="text", anchor="start", mono=False, italic=False):
        fill = self.t.get(color, color)
        fam = MONO if mono else SANS
        style = ' font-style="italic"' if italic else ""
        self.add(
            f'<text x="{x}" y="{y}" font-family="{fam}" font-size="{size}" font-weight="{weight}" '
            f'fill="{fill}" text-anchor="{anchor}"{style}>{escape(s)}</text>'
        )

    def lines(self, x, y, items, size=13, gap=19, color="muted", mono=False, anchor="start"):
        for i, s in enumerate(items):
            self.text(x, y + i * gap, s, size=size, color=color, mono=mono, anchor=anchor)

    def rect(self, x, y, w, h, fill="surface", stroke="border", rx=8, width=1, dash=None):
        d = f' stroke-dasharray="{dash}"' if dash else ""
        self.add(
            f'<rect x="{x}" y="{y}" width="{w}" height="{h}" rx="{rx}" fill="{self.t.get(fill, fill)}" '
            f'stroke="{self.t.get(stroke, stroke)}" stroke-width="{width}"{d}/>'
        )

    def line(self, pts, color="strong", width=1.6, dash=None, marker="arrow", start_marker=False):
        d = " ".join(("M" if i == 0 else "L") + f"{x} {y}" for i, (x, y) in enumerate(pts))
        da = f' stroke-dasharray="{dash}"' if dash else ""
        me = f' marker-end="url(#{marker})"' if marker else ""
        ms = f' marker-start="url(#{marker})"' if start_marker and marker else ""
        self.add(
            f'<path d="{d}" fill="none" stroke="{self.t.get(color, color)}" stroke-width="{width}"'
            f' stroke-linecap="round" stroke-linejoin="round"{da}{me}{ms}/>'
        )

    def pad(self, x, y, size=12, state="lit"):
        """A status lantern, as in the UI: dark (hollow), lit (beam) or done."""
        t = self.t
        if state == "lit":
            self.add(f'<rect x="{x - 3}" y="{y - 3}" width="{size + 6}" height="{size + 6}" rx="4" fill="{t["beam"]}" opacity="0.28"/>')
            self.add(f'<rect x="{x}" y="{y}" width="{size}" height="{size}" rx="2" fill="{t["beam"]}"/>')
        elif state == "done":
            self.add(f'<rect x="{x}" y="{y}" width="{size}" height="{size}" rx="2" fill="{t["ok"]}"/>')
        else:
            self.add(f'<rect x="{x + 0.75}" y="{y + 0.75}" width="{size - 1.5}" height="{size - 1.5}" rx="2" fill="none" stroke="{t["strong"]}" stroke-width="1.5"/>')

    def mark(self, x, y, scale=1.0, beam_len=0):
        """The Faros mark (ui/src/components/ui.tsx FarosMark), 24 units high."""
        t = self.t
        g = f'<g transform="translate({x} {y}) scale({scale})">'
        if beam_len:
            g += f'<polygon points="12.6,10.4 {23.6 + beam_len},2 {23.6 + beam_len},22 12.6,13.6" fill="{t["beam"]}" opacity="0.13"/>'
        g += (
            f'<polygon points="12.6,10.4 23.6,6 23.6,18 12.6,13.6" fill="{t["beam"]}" opacity="0.4"/>'
            f'<polygon points="12.6,11.7 23.6,11.5 23.6,12.5 12.6,12.3" fill="{t["beam"]}"/>'
            f'<polygon points="7.8,6.6 12.5,9.3 12.5,14.7 7.8,17.4 3.1,14.7 3.1,9.3" fill="none" '
            f'stroke="{t["tower"]}" stroke-width="1.6" stroke-linejoin="round"/>'
            f'<polygon points="7.8,9.4 10.4,12 7.8,14.6 5.2,12" fill="{t["beam"]}"/>'
            "</g>"
        )
        self.add(g)

    def chip(self, x, y, label, color="accent"):
        w = int(len(label) * 7.4 + 26)
        self.rect(x, y, w, 26, fill="surface", stroke=color, rx=13)
        self.text(x + w / 2, y + 17.5, label, size=12.5, weight=600, color=color, anchor="middle")
        return w

    def cylinder(self, x, y, w, h, label, sub=None):
        t = self.t
        ry = 7
        self.add(
            f'<path d="M{x} {y + ry} v{h - 2 * ry} a{w / 2} {ry} 0 0 0 {w} 0 v{-(h - 2 * ry)}" '
            f'fill="{t["surface2"]}" stroke="{t["border"]}"/>'
            f'<ellipse cx="{x + w / 2}" cy="{y + ry}" rx="{w / 2}" ry="{ry}" fill="{t["surface"]}" stroke="{t["border"]}"/>'
        )
        self.text(x + w / 2, y + h / 2 + 8, label, size=13, weight=700, anchor="middle")
        if sub:
            self.text(x + w / 2, y + h / 2 + 25, sub, size=11.5, color="muted", anchor="middle")

    def box(self, x, y, w, h, title, body=(), fill="surface", stroke="border", title_color="text", mono_body=False, size=13):
        self.rect(x, y, w, h, fill=fill, stroke=stroke)
        self.text(x + 16, y + 26, title, size=14.5, weight=700, color=title_color)
        if body:
            self.lines(x + 16, y + 48, body, size=size, mono=mono_body)


# ---- diagrams ----


def hero(t):
    s = Svg(960, 230, t, "faros: code review by your own coding harness, on your own model")
    th = THEMES[t]
    # A long, faint beam across the banner from the lantern.
    s.add(f'<polygon points="118,64 960,0 960,150" fill="{th["beam"]}" opacity="0.08"/>')
    s.mark(52, 36, scale=5.6)
    s.text(212, 122, "faros", size=76, weight=800, color="text")
    s.text(214, 158, "Code review by your own coding harness, on your own model.", size=18, color="muted")
    x = 214
    for label in ["Claude Code reviews", "Runners you own", "Your model, your keys", "Self-host it"]:
        x += s.chip(x, 178, label) + 10
    return s


def architecture(t):
    s = Svg(960, 560, t, "faros architecture: GitHub, the faros server, runners and cluster agents")

    # People.
    s.box(352, 24, 256, 62, "You and your team", ["web UI  ·  faros CLI  ·  /review"], fill="surface2")
    s.line([(480, 86), (480, 128)], color="accent", marker="arrow-accent")
    s.text(490, 112, "sign in (GitHub, OIDC)", size=11.5, color="muted")

    # GitHub.
    s.box(28, 160, 220, 150, "GitHub", ["pull requests", "comments and threads", "check runs", "GitHub App or user token"])

    # Server.
    s.rect(300, 130, 360, 290, fill="surface", stroke="accent", width=1.6, rx=12)
    s.mark(318, 144, scale=1.15)
    s.text(350, 164, "faros server", size=17, weight=800, color="text")
    s.text(350, 182, "one Go binary, UI embedded", size=11.5, color="muted")
    rows = [
        ("Webhook ingest", "signature checked, stored once"),
        ("Rules, prompts, skills", "+ .faros/review.md"),
        ("Dispatcher", "picks an online runner"),
        ("API: gRPC + REST", "for the UI, CLI and runners"),
    ]
    for i, (a, b) in enumerate(rows):
        y = 200 + i * 40
        s.rect(318, y, 324, 32, fill="surface2", stroke="surface2", rx=6)
        s.text(330, y + 21, a, size=13, weight=600)
        s.text(630, y + 21, b, size=11.5, color="muted", anchor="end")
    s.cylinder(400, 440, 160, 64, "Postgres", "state, queue, row-level security")
    s.line([(480, 420), (480, 438)], marker=None)

    # GitHub <-> server.
    s.line([(248, 205), (298, 205)], color="accent", marker="arrow-accent")
    s.text(273, 196, "webhooks", size=11, color="muted", anchor="middle")
    s.line([(298, 270), (250, 270)], color="accent", marker="arrow-accent")
    s.text(273, 290, "reviews", size=11, color="muted", anchor="middle")

    # Runners.
    s.box(712, 140, 222, 124, "Runner on a machine", ["laptop, VM or CI box", "launchd / systemd service", "Claude Code + git"])
    s.pad(906, 152, state="lit")
    s.box(712, 290, 222, 130, "Cluster agent", ["Helm chart in your cluster", "one pod per review"])
    for i in range(3):
        s.rect(728 + i * 64, 372, 56, 34, fill="surface2", stroke="border", rx=6)
        s.text(756 + i * 64, 394, "pod", size=12, color="muted", anchor="middle", mono=True)
    s.pad(906, 302, state="lit")

    # Tunnels: the runner dials out; the server calls back through it.
    for y in (202, 352):
        s.line([(710, y - 8), (662, y - 8)], color="beam", marker="arrow-beam")
        s.line([(662, y + 8), (710, y + 8)], color="beam", marker="arrow-beam", dash="4 4")
    s.text(686, 186, "dial out", size=11, color="beam", anchor="middle", weight=600)

    # Model.
    s.box(712, 448, 222, 84, "Your model", ["the harness's own login,", "or a model credential"], fill="beam_soft", stroke="beam")
    s.line([(823, 420), (823, 446)], color="beam", marker="arrow-beam")

    # Footer.
    s.text(28, 470, "Runners and agents only dial out (WebSocket on 443);", size=12.5, color="muted")
    s.text(28, 489, "the server calls them back through that tunnel.", size=12.5, color="muted")
    s.text(28, 516, "Nothing needs an inbound port. The server never", size=12.5, color="muted")
    s.text(28, 535, "calls a model or holds cluster credentials.", size=12.5, color="muted")
    return s


def lifecycle(t):
    s = Svg(960, 336, t, "How a review runs, from pull request to posted review")
    s.text(28, 40, "How a review runs", size=18, weight=800)
    steps = [
        ("Pull request", ["opened or pushed,", "or /review in a comment"]),
        ("Webhook in", ["signature checked,", "delivery stored once"]),
        ("Rule resolved", ["prompt, skills,", ".faros/review.md"]),
        ("Dispatched", ["to an online runner", "over its tunnel"]),
        ("Harness reviews", ["a real checkout,", "read-only by default"]),
        ("Review posted", ["inline findings,", "check run completed"]),
    ]
    x0, step = 40, 152
    y = 100
    s.line([(x0 + 6, y + 6), (x0 + 5 * step + 6, y + 6)], color="border", width=2, marker=None)
    s.add(
        f'<path d="M{x0 + 4 * step + 6} {y + 6} L{x0 + 5 * step + 6} {y + 6}" stroke="{THEMES[t]["beam"]}" stroke-width="2.4"/>'
    )
    for i, (title, body) in enumerate(steps):
        x = x0 + i * step
        state = "lit" if i == 4 else "done" if i < 4 else "hollow"
        if i == 5:
            state = "done"
        s.pad(x, y, size=13, state=state)
        s.text(x, y + 44, f"{i + 1}", size=12, weight=700, color="accent")
        s.text(x + 16, y + 44, title, size=14, weight=700)
        s.lines(x, y + 66, body, size=12.5, gap=18)
    # Follow-up loop.
    th = THEMES[t]
    s.add(
        f'<path d="M{x0 + 5 * step + 6} {y + 120} C {x0 + 5 * step + 6} {y + 170}, {x0 + 3 * step + 6} {y + 170}, {x0 + 3 * step + 6} {y + 122}" '
        f'fill="none" stroke="{th["accent"]}" stroke-width="1.6" stroke-dasharray="5 4" marker-end="url(#arrow-accent)"/>'
    )
    s.text(x0 + 4 * step + 6, y + 178, "a reply that mentions the reviewer starts a follow-up run", size=12.5, color="accent", anchor="middle")
    s.text(28, 318, "An earlier run on the same pull request is cancelled. The pull request's head is never a source of configuration.", size=12, color="muted")
    return s


def features(t):
    s = Svg(960, 360, t, "What faros does")
    s.text(28, 40, "What it does", size=18, weight=800)
    cards = [
        ("Reviews", ["Findings inline on the diff,", "a summary and a check run."]),
        ("Follow-ups", ["Reply to a comment and", "mention the reviewer: it answers."]),
        ("Opens pull requests", ["Ask for a fix. Commits go through", "GitHub's API, never the runner."]),
        ("Deep dive", ["Per runner: may build and run", "the project's tests to check."]),
        ("Digests", ["What needs you, on a schedule:", "Slack, Mattermost, Discord."]),
        ("Your rules", ["Rules, prompts and skills per", "org and repository."]),
    ]
    w, h = 288, 120
    for i, (title, body) in enumerate(cards):
        col, row = i % 3, i // 3
        x, y = 28 + col * (w + 18), 64 + row * (h + 22)
        s.rect(x, y, w, h, fill="surface", stroke="border", rx=10)
        s.pad(x + 18, y + 20, size=12, state="lit" if i == 0 else "done")
        s.text(x + 42, y + 31, title, size=15, weight=700)
        s.lines(x + 18, y + 62, body, size=13, gap=20)
    return s


def dev_setups(t):
    s = Svg(960, 370, t, "Three ways to run faros while developing")
    s.text(28, 40, "Three ways to run it", size=18, weight=800)
    cols = [
        (
            "Single binary",
            "fastest loop for Go and UI work",
            ["make build", "make dev-postgres", "make dev-server", "bin/faros runner start …"],
            ["Postgres in Docker :5433", "server on :8080, --dev login", "runner on this machine"],
        ),
        (
            "Tilt on kind",
            "the production chart, end to end",
            ["make tilt-up", "make dev-webhook-relay", "make kind-down"],
            ["kind cluster 'faros'", "chart, Postgres and Dex", "a runner on this machine", "cluster agent, UI hot reload"],
        ),
        (
            "Tests only",
            "what CI runs on every PR",
            ["make test", "make test-db", "make verify"],
            ["store tests need Postgres:", "test-db starts a throwaway one", "verify = Prow's verify job"],
        ),
    ]
    w = 288
    for i, (title, sub, cmds, notes) in enumerate(cols):
        x = 28 + i * (w + 18)
        s.rect(x, 62, w, 284, fill="surface", stroke="accent" if i == 0 else "border", rx=10, width=1.6 if i == 0 else 1)
        s.text(x + 18, 92, title, size=16, weight=800)
        s.text(x + 18, 112, sub, size=12.5, color="muted")
        s.rect(x + 14, 128, w - 28, 26 + 24 * len(cmds), fill="surface2", stroke="surface2", rx=6)
        for j, c in enumerate(cmds):
            s.text(x + 26, 152 + j * 24, "$ " + c, size=12.5, mono=True, color="text")
        y = 128 + 26 + 24 * len(cmds) + 30
        for j, n in enumerate(notes):
            s.pad(x + 18, y + j * 24 - 10, size=9, state="done")
            s.text(x + 36, y + j * 24, n, size=12.5, color="muted")
    return s


def code_map(t):
    s = Svg(960, 560, t, "Code map: where things live and what generates what")
    s.text(28, 40, "Code map", size=18, weight=800)

    # Codegen pipeline across the top.
    s.text(932, 40, "API: edit the protos, then regenerate", size=12.5, color="muted", anchor="end")
    gen = [
        ("api/proto/faros/v1", "source of truth"),
        ("api/gen/faros/v1", "Go, gRPC, gateway"),
        ("api/openapi", "faros.swagger.json"),
        ("ui/src/api/schema.ts", "UI types"),
    ]
    for i, (a, b) in enumerate(gen):
        x = 28 + i * 230
        s.rect(x, 86, 204, 54, fill="accent_soft" if i == 0 else "surface", stroke="accent" if i == 0 else "border")
        s.text(x + 14, 109, a, size=12.5, mono=True, weight=600)
        s.text(x + 14, 128, b, size=11.5, color="muted")
        if i == 1:
            s.line([(x - 26, 113), (x - 2, 113)], color="accent", marker="arrow-accent")
        elif i == 2:
            # make proto writes the Swagger spec from the protos too.
            s.add(f'<path d="M130 86 C 130 66, {x + 102} 66, {x + 102} 84" fill="none" stroke="{self_accent(s)}" '
                  'stroke-width="1.6" stroke-linecap="round" marker-end="url(#arrow-accent)"/>')
        elif i == 3:
            s.line([(x - 26, 113), (x - 2, 113)], color="accent", marker="arrow-accent")
    s.text(28 + 345, 158, "make proto writes both", size=11, color="accent", anchor="middle", mono=True)
    s.text(28 + 690 - 13, 158, "npm run gen", size=11, color="accent", anchor="middle", mono=True)

    # Runtime packages.
    s.box(28, 186, 200, 80, "cmd/faros", ["one binary:", "server, runner, agent, CLI"])
    s.box(28, 290, 200, 96, "pkg/cli", ["cobra commands;", "pkg/client dials", "the server for them"])
    s.line([(128, 266), (128, 288)])

    s.rect(258, 186, 420, 200, fill="surface", stroke="accent", rx=10, width=1.6)
    s.text(274, 212, "pkg/server", size=14.5, weight=700)
    s.text(370, 212, "the control plane", size=12, color="muted")
    inner = [
        ("auth.go, oidc.go", "sign-in, sessions"),
        ("services.go", "gRPC services"),
        ("runs.go, review.go", "dispatch, prompt, post"),
        ("followup.go, ownedpr.go", "replies, fix PRs"),
        ("digest*.go", "digests"),
        ("codeprovider.go, poller.go", "webhooks, polling"),
    ]
    for i, (a, b) in enumerate(inner):
        col, row = i % 2, i // 2
        x, y = 272 + col * 202, 226 + row * 50
        s.rect(x, y, 192, 42, fill="surface2", stroke="surface2", rx=6)
        s.text(x + 10, y + 18, a, size=11.5, mono=True, weight=600)
        s.text(x + 10, y + 34, b, size=11.5, color="muted")
    s.line([(228, 330), (256, 330)])

    s.box(708, 186, 224, 92, "pkg/store", ["Postgres access", "migrations/*.sql (embedded)", "scope.go: row-level security"])
    s.line([(678, 232), (706, 232)])
    s.box(708, 294, 224, 92, "pkg/codeprovider/github", ["apps, installations,", "pulls, comments, changes"])
    s.line([(678, 340), (706, 340)])

    # Bottom row: tunnel, runner, agent, ui.
    s.box(28, 414, 200, 116, "ui/", ["React + Vite", "built into ui/dist,", "embedded by ui/embed.go"])
    s.line([(228, 470), (256, 380)], dash="4 4")
    s.box(258, 414, 200, 116, "pkg/tunnel", ["reverse dialer:", "runner dials out,", "server calls back"], stroke="beam")
    s.line([(358, 386), (358, 412)], color="beam", marker="arrow-beam")
    s.box(478, 414, 220, 116, "pkg/runner", ["checkout, harness,", "claude.go adapter,", "install.go: services"], stroke="beam")
    s.line([(458, 470), (476, 470)], color="beam", marker="arrow-beam", start_marker=True)
    s.box(718, 414, 214, 116, "pkg/agent", ["cluster agent:", "one pod per review,", "runs pkg/runner in it"])
    s.line([(718, 470), (700, 470)])
    return s


def self_accent(s):
    return s.t["accent"]


DIAGRAMS = {
    "hero": hero,
    "architecture": architecture,
    "review-lifecycle": lifecycle,
    "features": features,
    "dev-setups": dev_setups,
    "code-map": code_map,
}


def main():
    out = sys.argv[1] if len(sys.argv) > 1 else os.path.join(os.path.dirname(__file__), "..", "..", "docs", "images")
    os.makedirs(out, exist_ok=True)
    for name, fn in DIAGRAMS.items():
        for theme in THEMES:
            path = os.path.join(out, f"{name}-{theme}.svg")
            with open(path, "w") as f:
                f.write(fn(theme).render())
    print(f"wrote {len(DIAGRAMS) * len(THEMES)} files to {os.path.normpath(out)}")


if __name__ == "__main__":
    main()
