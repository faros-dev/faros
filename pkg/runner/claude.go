package runner

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	reagentv1 "github.com/railgrid/reagent/api/gen/reagent/v1"
)

// reviewSchema is the JSON Schema a harness's answer must satisfy.
const reviewSchema = `{
  "type": "object",
  "properties": {
    "summary": {"type": "string"},
    "findings": {
      "type": "array",
      "items": {
        "type": "object",
        "properties": {
          "path": {"type": "string"},
          "start_line": {"type": "integer"},
          "end_line": {"type": "integer"},
          "severity": {"type": "string", "enum": ["info", "warning", "error"]},
          "body": {"type": "string"},
          "suggestion": {"type": "string"}
        },
        "required": ["path", "start_line", "end_line", "severity", "body"]
      }
    }
  },
  "required": ["summary", "findings"]
}`

// replySchema is the JSON Schema of a follow-up's answer.
const replySchema = `{
  "type": "object",
  "properties": {
    "reply": {"type": "string"}
  },
  "required": ["reply"]
}`

// changeSchema is replySchema for a follow-up that may change the code.
const changeSchema = `{
  "type": "object",
  "properties": {
    "reply": {"type": "string"},
    "commit_message": {"type": "string"},
    "pull_request_title": {"type": "string"},
    "pull_request_body": {"type": "string"}
  },
  "required": ["reply", "commit_message"]
}`

// digestSchema is the JSON Schema of a digest's answer: the lines to send,
// each about one of the events in the prompt.
const digestSchema = `{
  "type": "object",
  "properties": {
    "items": {
      "type": "array",
      "items": {
        "type": "object",
        "properties": {
          "key": {"type": "string"},
          "text": {"type": "string"}
        },
        "required": ["key", "text"]
      }
    },
    "note": {"type": "string"}
  },
  "required": ["items"]
}`

// claudeCode runs Claude Code in headless mode.
type claudeCode struct{}

// claudeArgs is how the review is confined. The pull request is untrusted, so
// the harness may read the checkout and run read-only git commands, and
// nothing else: no edits, no arbitrary shell, no network tools.
//
// With sandboxSettings, for a deep dive, it may also run any command, and
// those settings confine what a command can touch. Commands the sandbox
// cannot hold are refused, not asked about: nobody is there to answer.
//
// schema is the JSON Schema the answer must satisfy.
//
// editDir, when set, is the checkout, and the harness may also edit files
// there with its file tools: there and nowhere else, and not the repository's
// own .git directory, whose configuration can name commands for git to run.
func claudeArgs(schema, sandboxSettings, editDir string) []string {
	tools := "Read,Grep,Glob,Bash"
	if editDir != "" {
		tools += ",Edit,Write"
	}
	args := []string{
		"--print",
		"--output-format", "stream-json",
		"--verbose",
		"--json-schema", schema,
		"--no-session-persistence",
		// Only the user's own settings. Project settings come from the
		// checkout, which is the pull request: they could define hooks or
		// grant permissions, so they must not be loaded.
		"--setting-sources", "user",
		// Likewise no MCP servers from the checkout.
		"--strict-mcp-config",
		"--tools", tools,
		"--allowedTools",
		"Read", "Grep", "Glob",
		"Bash(git diff:*)", "Bash(git log:*)", "Bash(git show:*)",
		"Bash(git status:*)", "Bash(git blame:*)", "Bash(git ls-files:*)",
	}
	if editDir != "" {
		// A rule that starts with two slashes is an absolute path.
		args = append(args, "Edit(/"+editDir+"/**)", "--disallowedTools", "Edit(/"+editDir+"/.git/**)")
	}
	if sandboxSettings != "" {
		args = append(args, "--settings", sandboxSettings, "--permission-prompts", "none")
	}
	return args
}

// modelEnvVars are the variables that decide which account and endpoint
// Claude Code uses.
var modelEnvVars = []string{
	"ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN", "ANTHROPIC_BASE_URL", "ANTHROPIC_MODEL",
	"CLAUDE_CODE_OAUTH_TOKEN", "CLAUDE_CODE_USE_BEDROCK", "CLAUDE_CODE_USE_VERTEX",
}

// claudeEnv is the environment for a review that uses an org's model
// credential. Whatever this machine has configured for itself is removed
// first, so the review runs on the org's account and endpoint and never on a
// mixture of the two.
func claudeEnv(base []string, m *reagentv1.ModelAccess) []string {
	env := make([]string, 0, len(base)+3)
	for _, kv := range base {
		name, _, _ := strings.Cut(kv, "=")
		drop := false
		for _, v := range modelEnvVars {
			drop = drop || name == v
		}
		if !drop {
			env = append(env, kv)
		}
	}
	switch m.GetAuthScheme() {
	case "bearer":
		env = append(env, "ANTHROPIC_AUTH_TOKEN="+m.GetSecret())
	case "oauth_token":
		// What "claude setup-token" prints. Claude Code accepts it only here.
		env = append(env, "CLAUDE_CODE_OAUTH_TOKEN="+m.GetSecret())
	default:
		env = append(env, "ANTHROPIC_API_KEY="+m.GetSecret())
	}
	if m.GetBaseUrl() != "" {
		env = append(env, "ANTHROPIC_BASE_URL="+m.GetBaseUrl())
	}
	return env
}

func (claudeCode) Review(ctx context.Context, task harnessTask, emit func(kind, text string)) (*reviewOutput, error) {
	dir, prompt, model, box := task.Dir, task.Prompt, task.Model, task.Box
	bin, err := exec.LookPath(harnessBinaries[HarnessClaudeCode])
	if err != nil {
		return nil, errors.New("Claude Code is not installed on this runner (no `claude` on PATH)")
	}
	// nil means this process's environment as it is.
	var env []string
	if box != nil {
		env = box.environ(os.Environ())
	}
	if model != nil {
		if env == nil {
			env = os.Environ()
		}
		env = claudeEnv(env, model)
	}
	settings := ""
	if box != nil {
		settings = box.settings(env)
	}
	editDir := ""
	if task.MayEdit {
		// Rules are matched against the real path.
		if editDir, err = filepath.EvalSymlinks(dir); err != nil {
			return nil, fmt.Errorf("resolve the checkout: %w", err)
		}
	}
	args := claudeArgs(task.Schema, settings, editDir)
	for _, d := range task.ReadDirs {
		args = append(args, "--add-dir", d)
	}
	if model.GetModel() != "" {
		args = append(args, "--model", model.GetModel())
	}
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Env = env
	cmd.Dir = dir
	cmd.Stdin = strings.NewReader(prompt)
	killGroup(cmd)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("start Claude Code: %w", err)
	}

	var final *claudeResult
	scanner := bufio.NewScanner(stdout)
	scanner.Buffer(make([]byte, 0, 1<<20), 64<<20)
	for scanner.Scan() {
		if res := handleClaudeLine(scanner.Bytes(), emit); res != nil {
			final = res
		}
	}
	waitErr := cmd.Wait()
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if final == nil {
		detail := lastLines(strings.TrimSpace(stderr.String()), 5)
		if detail == "" && waitErr != nil {
			detail = waitErr.Error()
		}
		return nil, fmt.Errorf("Claude Code exited without a result: %s", detail)
	}
	if final.IsError {
		return nil, errors.New(claudeFailure(final, stderr.String()))
	}
	return parseReview(final)
}

type claudeResult struct {
	Subtype string `json:"subtype"`
	IsError bool   `json:"is_error"`
	Result  string `json:"result"`
	// Errors is where a failed run says why: Result is empty then.
	Errors           []string        `json:"errors"`
	StructuredOutput json.RawMessage `json:"structured_output"`
}

// claudeFailure is the message for a run Claude Code ended with an error. The
// subtype alone ("error_during_execution") says nothing, so the message
// carries whatever else there is: the result text and the list of errors, or,
// when there is neither, the end of stderr.
func claudeFailure(res *claudeResult, stderr string) string {
	var why []string
	if t := strings.TrimSpace(res.Result); t != "" {
		why = append(why, t)
	}
	for _, e := range res.Errors {
		if t := strings.TrimSpace(e); t != "" {
			why = append(why, t)
		}
	}
	msg := "Claude Code reported an error"
	if res.Subtype != "" {
		msg += " (" + res.Subtype + ")"
	}
	if len(why) > 0 {
		msg += ": " + truncate(strings.Join(why, "\n"), 2000)
	}
	if len(why) > 0 {
		// Stderr then says the same thing a second time.
		return msg
	}
	if tail := lastLines(strings.TrimSpace(stderr), 10); tail != "" {
		return msg + "\nLast output on stderr:\n" + truncate(tail, 2000)
	}
	return msg + ". It gave no reason. Run `claude --print hello` on the runner as the runner's user to see it fail there."
}

// handleClaudeLine turns one line of stream-json into progress events and
// returns the final result when the line is it.
func handleClaudeLine(line []byte, emit func(kind, text string)) *claudeResult {
	var msg struct {
		Type    string `json:"type"`
		Message struct {
			Content []struct {
				Type  string          `json:"type"`
				Text  string          `json:"text"`
				Name  string          `json:"name"`
				Input json.RawMessage `json:"input"`
			} `json:"content"`
		} `json:"message"`
	}
	if err := json.Unmarshal(line, &msg); err != nil {
		return nil
	}
	switch msg.Type {
	case "assistant":
		for _, c := range msg.Message.Content {
			switch c.Type {
			case "text":
				if t := strings.TrimSpace(c.Text); t != "" {
					emit("log", truncate(t, 4000))
				}
			case "tool_use":
				emit("tool", c.Name+" "+toolSummary(c.Input))
			}
		}
	case "result":
		var res claudeResult
		if err := json.Unmarshal(line, &res); err == nil {
			return &res
		}
	}
	return nil
}

// toolSummary shows the one argument that says what a tool call did.
func toolSummary(input json.RawMessage) string {
	var args map[string]any
	if err := json.Unmarshal(input, &args); err != nil {
		return ""
	}
	for _, key := range []string{"command", "file_path", "pattern", "path"} {
		if v, ok := args[key].(string); ok && v != "" {
			return truncate(v, 300)
		}
	}
	return ""
}

// parseReview reads the review, or a follow-up's reply, from the structured
// output, or failing that from a JSON object in the final text.
func parseReview(res *claudeResult) (*reviewOutput, error) {
	candidates := []string{}
	if len(res.StructuredOutput) > 0 && string(res.StructuredOutput) != "null" {
		candidates = append(candidates, string(res.StructuredOutput))
	}
	if start, end := strings.Index(res.Result, "{"), strings.LastIndex(res.Result, "}"); start >= 0 && end > start {
		candidates = append(candidates, res.Result[start:end+1])
	}
	for _, c := range candidates {
		var out reviewOutput
		if err := json.Unmarshal([]byte(c), &out); err == nil && (out.Summary != "" || len(out.Findings) > 0 || out.Reply != nil || out.Items != nil) {
			return &out, nil
		}
	}
	return nil, errors.New("the harness did not return an answer in the expected JSON shape")
}
