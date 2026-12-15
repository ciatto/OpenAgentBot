package main

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"github.com/ciatto/OpenAgentBot/internal/marketplace"
	"github.com/jackc/pgx/v5"
)

// prepareMarketplaceSkills validates all contents before any mutation. Imported
// text is community content and must be explicitly enabled by the operator.
func prepareMarketplaceSkills(listing marketplace.Listing) ([]Skill, error) {
	specs := append([]marketplace.SkillSpec{}, listing.Manifest.Skills...)
	if listing.Manifest.Skill != nil {
		specs = append(specs, *listing.Manifest.Skill)
	}
	if len(specs) > 100 {
		return nil, errInvalid
	}
	out := make([]Skill, 0, len(specs))
	seen := map[string]bool{}
	for _, v := range specs {
		sk := Skill{Name: strings.TrimSpace(v.Name), Description: strings.TrimSpace(v.Description), Procedure: strings.TrimSpace(v.Procedure),
			SourceKind: "imported", SourceRef: "marketplace://" + listing.Slug, SourceVersion: v.Version, TrustLevel: "community", Enabled: false}
		if sk.Name == "" || len(sk.Name) > 120 || len(sk.Description) > 1024 || sk.Procedure == "" || len(sk.Procedure) > 100000 || seen[sk.Name] {
			return nil, errInvalid
		}
		seen[sk.Name] = true
		sk.ContentHash = marketplace.DigestSkill(sk.Name, sk.Description, sk.Procedure)
		if err := normalizeSkillMetadata(&sk); err != nil {
			return nil, err
		}
		out = append(out, sk)
	}
	return out, nil
}

// A unique constraint is the final conflict check, including concurrent
// ordinary skill writers. No update branch is permitted.
func insertMarketplaceSkillTx(ctx context.Context, tx pgx.Tx, who actor, in Skill) (Skill, error) {
	if in.SourceKind != "imported" || in.TrustLevel != "community" || in.Enabled || in.ID != "" || in.AllowedTools != "" {
		return in, errInvalid
	}
	in.ID = newID("skill")
	metadata, err := json.Marshal(in.Metadata)
	if err != nil {
		return in, err
	}
	err = tx.QueryRow(ctx, `INSERT INTO bot_skills(workspace_id,id,bot_id,name,description,procedure,source_kind,source_ref,source_version,format_version,metadata,trust_level,content_hash,enabled)
 VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11::jsonb,'community',$12,false)
 ON CONFLICT(workspace_id,bot_id,name) DO NOTHING
 RETURNING id,usage_count,created_at,updated_at`, who.workspace, in.ID, in.BotID, in.Name, in.Description, in.Procedure, in.SourceKind, in.SourceRef, in.SourceVersion, in.FormatVersion, string(metadata), in.ContentHash).Scan(&in.ID, &in.UsageCount, &in.CreatedAt, &in.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return in, errConflict
	}
	if err != nil {
		return in, err
	}
	if _, err = tx.Exec(ctx, `INSERT INTO bot_audit(workspace_id,actor_id,action,resource_id) VALUES($1,$2,'skill.saved',$3)`, who.workspace, who.subject, in.ID); err != nil {
		return in, err
	}
	_, err = tx.Exec(ctx, `INSERT INTO bot_skill_revisions(workspace_id,skill_id,revision,name,description,procedure,metadata,content_hash,created_by) VALUES($1,$2,1,$3,$4,$5,$6::jsonb,$7,$8)`, who.workspace, in.ID, in.Name, in.Description, in.Procedure, string(metadata), in.ContentHash, who.subject)
	return in, err
}
