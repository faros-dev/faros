package server

import (
	"errors"
	"testing"

	reagentv1 "github.com/railgrid/reagent/api/gen/reagent/v1"
	"github.com/railgrid/reagent/pkg/store"
)

func TestGlob(t *testing.T) {
	cases := []struct {
		pattern, name string
		want          bool
	}{
		{"acme/api", "acme/api", true},
		{"acme/api", "acme/api-v2", false},
		{"acme/*", "acme/api", true},
		{"acme/*", "other/api", false},
		{"*", "acme/api", false}, // * stays within a segment
		{"**", "acme/api", true},
		{"main", "main", true},
		{"release/*", "release/1.2", true},
		{"release/*", "release/1.2/hotfix", false},
		{"src/**", "src/a/b/c.go", true},
		{"src/**", "src", false},
		{"src/**", "lib/src/a.go", false},
		{"src/", "src/a/b.go", true}, // trailing slash means everything beneath
		{"**/*.go", "main.go", true}, // **/ also matches no directories
		{"**/*.go", "a/b/main.go", true},
		{"**/*.go", "a/b/main.go.txt", false},
		{"*.go", "a/main.go", false},
		{"docs/**/*.md", "docs/README.md", true},
		{"docs/**/*.md", "docs/a/b/x.md", true},
		{"file?.txt", "file1.txt", true},
		{"file?.txt", "file/.txt", false},
		// Regex metacharacters in a pattern are literal.
		{"a.b", "aXb", false},
		{"a+b(c)", "a+b(c)", true},
		{"[abc]", "a", false},
	}
	for _, c := range cases {
		re, err := compileGlob(c.pattern)
		if err != nil {
			t.Errorf("compileGlob(%q): %v", c.pattern, err)
			continue
		}
		if got := re.MatchString(c.name); got != c.want {
			t.Errorf("%q vs %q = %v, want %v", c.pattern, c.name, got, c.want)
		}
	}
	if _, err := compileGlob(""); err == nil {
		t.Error("an empty pattern must be rejected")
	}
}

func TestRuleMatches(t *testing.T) {
	calls := 0
	files := func() ([]string, error) {
		calls++
		return []string{"docs/readme.md", "src/api/handler.go"}, nil
	}
	match := func(r *store.Rule, repo, branch string) bool {
		t.Helper()
		ok, err := ruleMatches(r, repo, branch, files)
		if err != nil {
			t.Fatal(err)
		}
		return ok
	}

	if !match(&store.Rule{}, "acme/api", "main") {
		t.Error("a rule with no conditions must match everything")
	}
	if calls != 0 {
		t.Error("changed files were fetched for a rule that does not restrict paths")
	}

	r := &store.Rule{Repositories: []string{"acme/*"}, BaseBranches: []string{"main", "release/*"}, Paths: []string{"src/**"}}
	if !match(r, "acme/api", "main") {
		t.Error("all three conditions hold but the rule did not match")
	}
	if match(r, "other/api", "main") {
		t.Error("matched the wrong repository")
	}
	if match(r, "acme/api", "develop") {
		t.Error("matched the wrong branch")
	}
	// Conditions are ANDed: the right repository and branch are not enough
	// when no changed file matches.
	if match(&store.Rule{Repositories: []string{"acme/*"}, Paths: []string{"migrations/**"}}, "acme/api", "main") {
		t.Error("matched although no changed file matches the paths")
	}
	// A cheap mismatch must not cost a call to the provider.
	before := calls
	match(&store.Rule{Repositories: []string{"nope/*"}, Paths: []string{"src/**"}}, "acme/api", "main")
	if calls != before {
		t.Error("changed files were fetched although the repository already ruled the rule out")
	}

	boom := errors.New("github down")
	if _, err := ruleMatches(&store.Rule{Paths: []string{"**"}}, "a/b", "main", func() ([]string, error) { return nil, boom }); !errors.Is(err, boom) {
		t.Errorf("a failure to list files must surface, got %v", err)
	}
}

func TestValidSkillFiles(t *testing.T) {
	file := func(path, content string) *reagentv1.SkillSource {
		return &reagentv1.SkillSource{Path: path, Content: content}
	}
	if _, err := validSkillFiles([]*reagentv1.SkillSource{file("SKILL.md", "x"), file("docs/errors.md", "y")}); err != nil {
		t.Errorf("valid skill rejected: %v", err)
	}
	bad := map[string][]*reagentv1.SkillSource{
		"no files":          nil,
		"no SKILL.md":       {file("notes.md", "x")},
		"SKILL.md nested":   {file("docs/SKILL.md", "x")},
		"parent escape":     {file("SKILL.md", "x"), file("../outside.md", "x")},
		"sneaky escape":     {file("SKILL.md", "x"), file("docs/../../outside.md", "x")},
		"absolute":          {file("SKILL.md", "x"), file("/etc/passwd", "x")},
		"backslash":         {file("SKILL.md", "x"), file(`docs\x.md`, "x")},
		"not clean":         {file("SKILL.md", "x"), file("./a.md", "x")},
		"duplicate by case": {file("SKILL.md", "x"), file("skill.md", "y")},
		"binary":            {file("SKILL.md", string([]byte{0xff, 0xfe}))},
		"too big":           {file("SKILL.md", string(make([]byte, maxSkillBytes+1)))},
	}
	for name, files := range bad {
		if _, err := validSkillFiles(files); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	many := []*reagentv1.SkillSource{file("SKILL.md", "x")}
	for i := 0; i < maxSkillFiles; i++ {
		many = append(many, file(string(rune('a'+i))+".md", "x"))
	}
	if _, err := validSkillFiles(many); err == nil {
		t.Error("too many files accepted")
	}
}

func TestValidPatterns(t *testing.T) {
	got, err := validPatterns([]string{" src/** ", "", "src/**", "docs/*"}, "path")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0] != "src/**" || got[1] != "docs/*" {
		t.Errorf("patterns not trimmed and deduplicated: %q", got)
	}
}
