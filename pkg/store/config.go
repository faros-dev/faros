package store

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"
)

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

func nonNilSkills(s []SkillSnapshot) []SkillSnapshot {
	if s == nil {
		return []SkillSnapshot{}
	}
	return s
}

func skillNames(skills []SkillSnapshot) []string {
	names := make([]string, 0, len(skills))
	for _, s := range skills {
		names = append(names, s.Name)
	}
	return names
}

// ---- prompts ----

// Prompt is an org's review instructions.
type Prompt struct {
	ID           string
	OrgID        string
	Name         string
	Instructions string
	Version      int32
	UpdatedAt    time.Time
	RuleCount    int32
}

const promptCols = `p.id, p.org_id, p.name, p.instructions, p.version, p.updated_at,
	(SELECT count(*) FROM rules r WHERE r.prompt_id=p.id)`

func scanPrompt(row pgx.Row) (*Prompt, error) {
	var p Prompt
	if err := row.Scan(&p.ID, &p.OrgID, &p.Name, &p.Instructions, &p.Version, &p.UpdatedAt, &p.RuleCount); err != nil {
		return nil, mapErr(err)
	}
	return &p, nil
}

// ListPrompts lists an org's prompts by name.
func (s *Store) ListPrompts(ctx context.Context, orgID string) ([]*Prompt, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+promptCols+` FROM prompts p WHERE p.org_id=$1 ORDER BY lower(p.name)`, orgID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (*Prompt, error) { return scanPrompt(row) })
}

// GetPrompt returns one prompt of an org.
func (s *Store) GetPrompt(ctx context.Context, orgID, id string) (*Prompt, error) {
	return scanPrompt(s.pool.QueryRow(ctx, `SELECT `+promptCols+` FROM prompts p WHERE p.org_id=$1 AND p.id=$2`, orgID, id))
}

// CreatePrompt stores a new prompt as version 1.
func (s *Store) CreatePrompt(ctx context.Context, orgID, name, instructions, userID string) (*Prompt, error) {
	var p *Prompt
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		var id string
		if err := tx.QueryRow(ctx, `INSERT INTO prompts (org_id, name, instructions, updated_by) VALUES ($1,$2,$3,$4) RETURNING id`,
			orgID, name, instructions, userID).Scan(&id); err != nil {
			return mapErr(err)
		}
		if _, err := tx.Exec(ctx, `INSERT INTO prompt_versions (prompt_id, version, instructions, created_by) VALUES ($1,1,$2,$3)`,
			id, instructions, userID); err != nil {
			return mapErr(err)
		}
		var err error
		p, err = scanPrompt(tx.QueryRow(ctx, `SELECT `+promptCols+` FROM prompts p WHERE p.id=$1`, id))
		return err
	})
	return p, err
}

// UpdatePrompt renames a prompt and, when the text changed, saves it as the
// next version.
func (s *Store) UpdatePrompt(ctx context.Context, orgID, id, name, instructions, userID string) (*Prompt, error) {
	var p *Prompt
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		var current string
		var version int32
		if err := tx.QueryRow(ctx, `SELECT instructions, version FROM prompts WHERE org_id=$1 AND id=$2 FOR UPDATE`, orgID, id).
			Scan(&current, &version); err != nil {
			return mapErr(err)
		}
		if instructions != current {
			version++
			if _, err := tx.Exec(ctx, `INSERT INTO prompt_versions (prompt_id, version, instructions, created_by) VALUES ($1,$2,$3,$4)`,
				id, version, instructions, userID); err != nil {
				return mapErr(err)
			}
		}
		if _, err := tx.Exec(ctx, `UPDATE prompts SET name=$2, instructions=$3, version=$4, updated_by=$5, updated_at=now() WHERE id=$1`,
			id, name, instructions, version, userID); err != nil {
			return mapErr(err)
		}
		var err error
		p, err = scanPrompt(tx.QueryRow(ctx, `SELECT `+promptCols+` FROM prompts p WHERE p.id=$1`, id))
		return err
	})
	return p, err
}

// DeletePrompt removes a prompt. Rules that used it fall back to the built-in
// instructions.
func (s *Store) DeletePrompt(ctx context.Context, orgID, id string) error {
	return s.deleteOwned(ctx, "prompts", orgID, id)
}

// deleteOwned deletes one row of an org-scoped table. The table name is
// always a literal chosen by this package.
func (s *Store) deleteOwned(ctx context.Context, table, orgID, id string) error {
	tag, err := s.pool.Exec(ctx, `DELETE FROM `+table+` WHERE org_id=$1 AND id=$2`, orgID, id)
	if err != nil {
		return mapErr(err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// ---- skills ----

// SkillFile is one file of a skill.
type SkillFile struct {
	Path    string `json:"path"`
	Content string `json:"content"`
}

// SkillSnapshot is a skill as handed to a run.
type SkillSnapshot struct {
	Name        string      `json:"name"`
	Description string      `json:"description"`
	Files       []SkillFile `json:"files"`
}

// Skill is reference material for the harness.
type Skill struct {
	ID          string
	OrgID       string
	Name        string
	Description string
	Files       []SkillFile
	Version     int32
	UpdatedAt   time.Time
	RuleCount   int32
}

// Size returns the number of files and their total size in bytes.
func (s *Skill) Size() (files, bytes int32) {
	for _, f := range s.Files {
		bytes += int32(len(f.Content))
	}
	return int32(len(s.Files)), bytes
}

const skillCols = `k.id, k.org_id, k.name, k.description, k.files, k.version, k.updated_at,
	(SELECT count(*) FROM rule_skills rs WHERE rs.skill_id=k.id)`

func scanSkill(row pgx.Row) (*Skill, error) {
	var k Skill
	if err := row.Scan(&k.ID, &k.OrgID, &k.Name, &k.Description, &k.Files, &k.Version, &k.UpdatedAt, &k.RuleCount); err != nil {
		return nil, mapErr(err)
	}
	return &k, nil
}

// ListSkills lists an org's skills by name, with their files.
func (s *Store) ListSkills(ctx context.Context, orgID string) ([]*Skill, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+skillCols+` FROM skills k WHERE k.org_id=$1 ORDER BY lower(k.name)`, orgID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (*Skill, error) { return scanSkill(row) })
}

// GetSkill returns one skill of an org.
func (s *Store) GetSkill(ctx context.Context, orgID, id string) (*Skill, error) {
	return scanSkill(s.pool.QueryRow(ctx, `SELECT `+skillCols+` FROM skills k WHERE k.org_id=$1 AND k.id=$2`, orgID, id))
}

// CreateSkill stores a new skill.
func (s *Store) CreateSkill(ctx context.Context, orgID, name, description string, files []SkillFile) (*Skill, error) {
	return scanSkill(s.pool.QueryRow(ctx, `
		WITH k AS (INSERT INTO skills (org_id, name, description, files) VALUES ($1,$2,$3,$4) RETURNING *)
		SELECT k.id, k.org_id, k.name, k.description, k.files, k.version, k.updated_at, 0::bigint FROM k`,
		orgID, name, description, files))
}

// UpdateSkill replaces a skill's description and files.
func (s *Store) UpdateSkill(ctx context.Context, orgID, id, description string, files []SkillFile) (*Skill, error) {
	tag, err := s.pool.Exec(ctx, `UPDATE skills SET description=$3, files=$4, version=version+1, updated_at=now()
		WHERE org_id=$1 AND id=$2`, orgID, id, description, files)
	if err != nil {
		return nil, mapErr(err)
	}
	if tag.RowsAffected() == 0 {
		return nil, ErrNotFound
	}
	return s.GetSkill(ctx, orgID, id)
}

// DeleteSkill removes a skill and detaches it from rules.
func (s *Store) DeleteSkill(ctx context.Context, orgID, id string) error {
	return s.deleteOwned(ctx, "skills", orgID, id)
}

// ---- rules ----

// Rule decides whether and how matching pull requests are reviewed.
type Rule struct {
	ID           string
	OrgID        string
	Name         string
	Enabled      bool
	Position     int32
	Repositories []string
	BaseBranches []string
	Paths        []string
	Skip         bool
	PromptID     *string
	ReviewDrafts bool
	RunnerLabels []string
	Harness      string
	SkillIDs     []string
	// ModelCredentialID is nil for the org default or the runner's own login.
	ModelCredentialID *string
	UpdatedAt         time.Time
}

const ruleCols = `r.id, r.org_id, r.name, r.enabled, r.position, r.repositories, r.base_branches, r.paths, r.skip,
	r.prompt_id, r.review_drafts, r.runner_labels, r.harness, r.model_credential_id,
	ARRAY(SELECT rs.skill_id::text FROM rule_skills rs JOIN skills k ON k.id=rs.skill_id WHERE rs.rule_id=r.id ORDER BY lower(k.name)),
	r.updated_at`

func scanRule(row pgx.Row) (*Rule, error) {
	var r Rule
	if err := row.Scan(&r.ID, &r.OrgID, &r.Name, &r.Enabled, &r.Position, &r.Repositories, &r.BaseBranches, &r.Paths,
		&r.Skip, &r.PromptID, &r.ReviewDrafts, &r.RunnerLabels, &r.Harness, &r.ModelCredentialID, &r.SkillIDs, &r.UpdatedAt); err != nil {
		return nil, mapErr(err)
	}
	return &r, nil
}

// ListRules lists an org's rules in evaluation order.
func (s *Store) ListRules(ctx context.Context, orgID string) ([]*Rule, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+ruleCols+` FROM rules r WHERE r.org_id=$1 ORDER BY r.position, r.created_at`, orgID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (*Rule, error) { return scanRule(row) })
}

// setRuleSkills replaces a rule's skills. Skills of other orgs are silently
// not attached; the caller validates beforehand to report that properly.
func setRuleSkills(ctx context.Context, tx pgx.Tx, orgID, ruleID string, skillIDs []string) error {
	if _, err := tx.Exec(ctx, `DELETE FROM rule_skills WHERE rule_id=$1`, ruleID); err != nil {
		return err
	}
	_, err := tx.Exec(ctx, `INSERT INTO rule_skills (rule_id, skill_id)
		SELECT $1, k.id FROM skills k WHERE k.org_id=$2 AND k.id = ANY($3::uuid[])`, ruleID, orgID, nonNil(skillIDs))
	return mapErr(err)
}

// CreateRule adds a rule after the org's existing ones.
func (s *Store) CreateRule(ctx context.Context, r *Rule) (*Rule, error) {
	var out *Rule
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		var id string
		if err := tx.QueryRow(ctx, `
			INSERT INTO rules (org_id, name, enabled, position, repositories, base_branches, paths, skip, prompt_id,
				review_drafts, runner_labels, harness, model_credential_id)
			VALUES ($1,$2,$3,(SELECT coalesce(max(position),0)+1 FROM rules WHERE org_id=$1),$4,$5,$6,$7,$8,$9,$10,$11,$12)
			RETURNING id`,
			r.OrgID, r.Name, r.Enabled, nonNil(r.Repositories), nonNil(r.BaseBranches), nonNil(r.Paths), r.Skip,
			r.PromptID, r.ReviewDrafts, nonNil(r.RunnerLabels), r.Harness, r.ModelCredentialID).Scan(&id); err != nil {
			return mapErr(err)
		}
		if err := setRuleSkills(ctx, tx, r.OrgID, id, r.SkillIDs); err != nil {
			return err
		}
		var err error
		out, err = scanRule(tx.QueryRow(ctx, `SELECT `+ruleCols+` FROM rules r WHERE r.id=$1`, id))
		return err
	})
	return out, err
}

// UpdateRule replaces everything about a rule except its position.
func (s *Store) UpdateRule(ctx context.Context, r *Rule) (*Rule, error) {
	var out *Rule
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `
			UPDATE rules SET name=$3, enabled=$4, repositories=$5, base_branches=$6, paths=$7, skip=$8, prompt_id=$9,
				review_drafts=$10, runner_labels=$11, harness=$12, model_credential_id=$13, updated_at=now()
			WHERE org_id=$1 AND id=$2`,
			r.OrgID, r.ID, r.Name, r.Enabled, nonNil(r.Repositories), nonNil(r.BaseBranches), nonNil(r.Paths), r.Skip,
			r.PromptID, r.ReviewDrafts, nonNil(r.RunnerLabels), r.Harness, r.ModelCredentialID)
		if err != nil {
			return mapErr(err)
		}
		if tag.RowsAffected() == 0 {
			return ErrNotFound
		}
		if err := setRuleSkills(ctx, tx, r.OrgID, r.ID, r.SkillIDs); err != nil {
			return err
		}
		out, err = scanRule(tx.QueryRow(ctx, `SELECT `+ruleCols+` FROM rules r WHERE r.id=$1`, r.ID))
		return err
	})
	return out, err
}

// DeleteRule removes a rule.
func (s *Store) DeleteRule(ctx context.Context, orgID, id string) error {
	return s.deleteOwned(ctx, "rules", orgID, id)
}

// ReorderRules sets the evaluation order. ids must be exactly the org's
// rules, each once; otherwise ErrConflict is returned and nothing changes.
func (s *Store) ReorderRules(ctx context.Context, orgID string, ids []string) error {
	return s.inTx(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT id::text FROM rules WHERE org_id=$1 FOR UPDATE`, orgID)
		if err != nil {
			return err
		}
		existing, err := pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil {
			return err
		}
		have := map[string]bool{}
		for _, id := range existing {
			have[id] = true
		}
		if len(ids) != len(existing) {
			return ErrConflict
		}
		for _, id := range ids {
			if !have[id] {
				return ErrConflict
			}
			delete(have, id) // also rejects duplicates
		}
		for i, id := range ids {
			if _, err := tx.Exec(ctx, `UPDATE rules SET position=$3 WHERE org_id=$1 AND id=$2`, orgID, id, i+1); err != nil {
				return mapErr(err)
			}
		}
		return nil
	})
}

// CountSkills reports how many of the given IDs are skills of the org, for
// validating references before they are stored.
func (s *Store) CountSkills(ctx context.Context, orgID string, ids []string) (int, error) {
	var n int
	err := s.pool.QueryRow(ctx, `SELECT count(*) FROM skills WHERE org_id=$1 AND id::text = ANY($2)`, orgID, nonNil(ids)).Scan(&n)
	return n, mapErr(err)
}
