package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"reflect"
	"regexp"
	"strings"
	"time"

	"github.com/ciatto/OpenAgentBot/internal/marketplace"
)

var validSlugRe = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{1,78}$`)

func sanitizeBotNickname(raw string) string {
	raw = strings.ToLower(strings.TrimSpace(raw))
	var b strings.Builder
	for _, r := range raw {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '_' {
			b.WriteRune(r)
		} else if r == '-' || r == ' ' {
			b.WriteByte('_')
		}
	}
	res := strings.Trim(b.String(), "_")
	if res == "" || res[0] < 'a' || res[0] > 'z' {
		res = "bot_" + res
	}
	if len(res) > 26 {
		res = res[:26]
	}
	if len(res) < 2 {
		res = "bot_imp"
	}
	return res
}

func filterValidPersonalities(in []string) []string {
	var out []string
	for _, p := range in {
		if validPersonality([]string{p}) {
			out = append(out, p)
		}
	}
	return out
}

func (a *application) allocateUniqueNickname(ctx context.Context, ws, preferred string) string {
	base := sanitizeBotNickname(preferred)
	candidate := base
	for i := 0; i < 20; i++ {
		if i > 0 {
			candidate = fmt.Sprintf("%s_%d", base, i+1)
			if len(candidate) > 31 {
				candidate = base[:26] + fmt.Sprintf("_%d", i+1)
			}
		}
		var exists bool
		_ = a.db.pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM bots WHERE workspace_id=$1 AND nickname=$2)`, ws, candidate).Scan(&exists)
		if !exists {
			return candidate
		}
	}
	return sanitizeBotNickname(base[:min(len(base), 16)] + "_" + newID("n")[2:8])
}

func (a *application) ensureBuiltinMarketplaceSeeded(ctx context.Context) error {
	for _, item := range marketplace.BuiltinCatalog() {
		if item.PriceCents != 0 {
			continue
		}
		manifestJSON, _ := json.Marshal(item.Manifest)
		_, err := a.db.pool.Exec(ctx, `
INSERT INTO bot_marketplace_listings(
 id,workspace_id,slug,kind,title,summary,description,category,author_name,author_subject,visibility,version,
 price_cents,currency,revenue_share_bps,rating_avg,manifest,share_token,published
) VALUES($1,'',$2,$3,$4,$5,$6,$7,$8,'builtin','public',$9,$10,'USD',8000,$11,$12::jsonb,$2,true)
ON CONFLICT(slug) DO UPDATE SET
 title=EXCLUDED.title,
 summary=EXCLUDED.summary,
 description=EXCLUDED.description,
 category=EXCLUDED.category,
 version=EXCLUDED.version,
 manifest=EXCLUDED.manifest,
 published=true
WHERE bot_marketplace_listings.author_subject='builtin'`,
			item.ID, item.Slug, item.Kind, item.Title, item.Summary, item.Description, item.Category,
			item.AuthorName, item.Version, item.PriceCents, item.RatingAvg, string(manifestJSON))
		if err != nil {
			return err
		}
	}
	return nil
}

func (a *application) queryMarketplaceListings(ctx context.Context, ws, kind, category, query string) ([]marketplace.Listing, error) {
	if err := a.ensureBuiltinMarketplaceSeeded(ctx); err != nil {
		return nil, err
	}
	rows, err := a.db.pool.Query(ctx, `
SELECT id,workspace_id,slug,kind,title,summary,description,category,author_name,author_subject,visibility,version,
       price_cents,currency,revenue_share_bps,install_count,rating_avg,manifest,published
FROM bot_marketplace_listings
WHERE published=true AND price_cents=0
  AND (visibility='public' OR workspace_id=$1 OR workspace_id='')
  AND ($2='' OR kind=$2)
  AND ($3='' OR LOWER(category)=LOWER($3))
  AND ($4='' OR title ILIKE '%'||$4||'%' OR summary ILIKE '%'||$4||'%' OR slug ILIKE '%'||$4||'%')
ORDER BY CASE WHEN workspace_id='' THEN 0 ELSE 1 END, install_count DESC, updated_at DESC
LIMIT 200`,
		ws, strings.TrimSpace(kind), strings.TrimSpace(category), strings.TrimSpace(query))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []marketplace.Listing{}
	for rows.Next() {
		var l marketplace.Listing
		var manifestRaw []byte
		if rows.Scan(&l.ID, &l.WorkspaceID, &l.Slug, &l.Kind, &l.Title, &l.Summary, &l.Description, &l.Category,
			&l.AuthorName, &l.AuthorSubject, &l.Visibility, &l.Version, &l.PriceCents, &l.Currency,
			&l.RevenueShareBPS, &l.InstallCount, &l.RatingAvg, &manifestRaw, &l.Published) == nil {
			if err := json.Unmarshal(manifestRaw, &l.Manifest); err != nil {
				return nil, errInvalid
			}
			l.ShareURL = "/open/marketplace/" + l.Slug
			l.DeepLinkURI = "ciatto://open/marketplace/" + l.Slug
			out = append(out, l)
		}
	}
	return out, rows.Err()
}

func (a *application) findMarketplaceListing(ctx context.Context, ws, slugOrID string) (marketplace.Listing, error) {
	if err := a.ensureBuiltinMarketplaceSeeded(ctx); err != nil {
		return marketplace.Listing{}, err
	}
	var l marketplace.Listing
	var manifestRaw []byte
	err := a.db.pool.QueryRow(ctx, `
SELECT id,workspace_id,slug,kind,title,summary,description,category,author_name,author_subject,visibility,version,
       price_cents,currency,revenue_share_bps,install_count,rating_avg,manifest,published
FROM bot_marketplace_listings
WHERE published=true AND price_cents=0 AND (slug=$2 OR id=$2) AND (visibility IN ('public','unlisted') OR workspace_id=$1 OR workspace_id='')`,
		ws, strings.TrimSpace(slugOrID)).Scan(
		&l.ID, &l.WorkspaceID, &l.Slug, &l.Kind, &l.Title, &l.Summary, &l.Description, &l.Category,
		&l.AuthorName, &l.AuthorSubject, &l.Visibility, &l.Version, &l.PriceCents, &l.Currency,
		&l.RevenueShareBPS, &l.InstallCount, &l.RatingAvg, &manifestRaw, &l.Published)
	if err != nil {
		return marketplace.Listing{}, err
	}
	if err := json.Unmarshal(manifestRaw, &l.Manifest); err != nil {
		return marketplace.Listing{}, errInvalid
	}
	l.ShareURL = "/open/marketplace/" + l.Slug
	l.DeepLinkURI = "ciatto://open/marketplace/" + l.Slug
	return l, nil
}

func (a *application) marketplaceListHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	kind := r.URL.Query().Get("kind")
	category := r.URL.Query().Get("category")
	q := r.URL.Query().Get("q")
	items, err := a.queryMarketplaceListings(r.Context(), who.workspace, kind, category, q)
	if err != nil {
		apiError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"listings": items})
}

func (a *application) marketplaceDetailHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	slug := strings.TrimSpace(r.PathValue("slug"))
	item, err := a.findMarketplaceListing(r.Context(), who.workspace, slug)
	if err != nil {
		writeError(w, http.StatusNotFound, "LISTING_NOT_FOUND", "Item não encontrado no Marketplace.")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"listing": item})
}

func (a *application) marketplacePublishHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	var in struct {
		Slug        string                      `json:"slug"`
		Kind        string                      `json:"kind"`
		Title       string                      `json:"title"`
		Summary     string                      `json:"summary"`
		Description string                      `json:"description"`
		Category    string                      `json:"category"`
		AuthorName  string                      `json:"author_name"`
		Visibility  string                      `json:"visibility"`
		Version     string                      `json:"version"`
		PriceCents  int                         `json:"price_cents"`
		BotID       string                      `json:"bot_id"`
		SkillID     string                      `json:"skill_id"`
		Manifest    marketplace.ListingManifest `json:"manifest"`
	}
	if err := readBody(w, r, &in); err != nil {
		apiError(w, errInvalid)
		return
	}
	if in.Kind == "" {
		in.Kind = "agent"
	}
	switch in.Kind {
	case "agent", "skill", "app", "template", "skill_pack":
	default:
		apiError(w, errInvalid)
		return
	}
	if in.Visibility == "" {
		in.Visibility = "public"
	}
	if in.Visibility != "public" && in.Visibility != "workspace" && in.Visibility != "unlisted" {
		apiError(w, errInvalid)
		return
	}
	if in.Version == "" {
		in.Version = "1.0.0"
	}
	if in.Category == "" {
		in.Category = "Comunidade"
	}
	if in.AuthorName == "" {
		in.AuthorName = who.subject
	}
	if in.PriceCents != 0 {
		writeError(w, http.StatusBadRequest, "PAID_LISTINGS_UNAVAILABLE", "Esta edição permite apenas publicações gratuitas.")
		return
	}

	// Optional publish straight from existing Bot ID
	if strings.TrimSpace(in.BotID) != "" && in.Manifest.Template == nil {
		bots, err := a.bots(r.Context(), who.workspace)
		if err != nil {
			apiError(w, err)
			return
		}
		for _, b := range bots {
			if b.ID == in.BotID {
				if in.Title == "" {
					in.Title = b.Name
				}
				if in.Summary == "" {
					in.Summary = b.Role
				}
				in.Manifest.Template = &marketplace.AgentTemplateSpec{
					Name:             b.Name,
					Nickname:         b.Nickname,
					Role:             b.Role,
					Instructions:     b.Instructions,
					Capabilities:     b.Capabilities,
					Responsibilities: b.Responsibilities,
					Personality:      b.Personality,
					DefaultProvider:  b.ProviderID,
					DefaultModel:     b.ModelID,
				}
				break
			}
		}
	}

	// Optional publish straight from existing Skill ID
	if strings.TrimSpace(in.SkillID) != "" && in.Manifest.Skill == nil {
		var skName, skDesc, skProc, skVer string
		if err := a.db.pool.QueryRow(r.Context(), `SELECT name,description,procedure,source_version FROM bot_skills WHERE workspace_id=$1 AND id=$2`, who.workspace, in.SkillID).Scan(&skName, &skDesc, &skProc, &skVer); err == nil {
			if in.Title == "" {
				in.Title = skName
			}
			if in.Summary == "" {
				in.Summary = skDesc
			}
			in.Manifest.Skill = &marketplace.SkillSpec{Name: skName, Description: skDesc, Procedure: skProc, Version: skVer}
		}
	}

	in.Title = strings.TrimSpace(in.Title)
	if in.Title == "" || len(in.Title) > 120 {
		apiError(w, errInvalid)
		return
	}

	slug := strings.ToLower(strings.TrimSpace(in.Slug))
	if slug == "" {
		slug = strings.ReplaceAll(sanitizeBotNickname(in.Title), "_", "-") + "-" + newID("s")[2:7]
	}
	if !validSlugRe.MatchString(slug) || slug == "payouts" {
		apiError(w, errInvalid)
		return
	}

	id := newID("mkt")
	shareTok, _ := randomID(12)
	manifestJSON, _ := json.Marshal(in.Manifest)

	_, err := a.db.pool.Exec(ctxOrReq(r), `
INSERT INTO bot_marketplace_listings(
 id,workspace_id,slug,kind,title,summary,description,category,author_name,author_subject,visibility,version,
 price_cents,currency,revenue_share_bps,manifest,share_token,published
) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,'USD',8000,$14::jsonb,$15,true)`,
		id, who.workspace, slug, in.Kind, in.Title, strings.TrimSpace(in.Summary), strings.TrimSpace(in.Description),
		in.Category, strings.TrimSpace(in.AuthorName), who.subject, in.Visibility, in.Version, in.PriceCents, string(manifestJSON), shareTok)
	if err != nil {
		apiError(w, err)
		return
	}

	listing, _ := a.findMarketplaceListing(r.Context(), who.workspace, slug)
	listing.ShareURL = "/open/marketplace/" + slug + "?share=" + shareTok
	listing.DeepLinkURI = "ciatto://open/marketplace/" + slug + "?share=" + shareTok
	writeJSON(w, http.StatusCreated, map[string]any{
		"listing":       listing,
		"share_url":     listing.ShareURL,
		"deep_link_uri": listing.DeepLinkURI,
	})
}

func ctxOrReq(r *http.Request) context.Context {
	return r.Context()
}

// A marketplace manifest is data, not authority to connect a service or grant tools.
func marketplaceInstallBoundary(manifest marketplace.ListingManifest, grants []string, autoUpdate bool) string {
	if manifest.MCP != nil {
		return "MCP_MANUAL_SETUP_REQUIRED"
	}
	if len(grants) != 0 || len(manifest.RequiredPermissions) != 0 {
		return "MARKETPLACE_PERMISSIONS_REQUIRE_REVIEW"
	}
	if autoUpdate {
		return "MARKETPLACE_AUTO_UPDATE_UNAVAILABLE"
	}
	return ""
}

func (a *application) marketplaceInstallHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	slug := strings.TrimSpace(r.PathValue("slug"))
	listing, err := a.findMarketplaceListing(r.Context(), who.workspace, slug)
	if err != nil {
		writeError(w, http.StatusNotFound, "LISTING_NOT_FOUND", "Item não encontrado no Marketplace.")
		return
	}
	var in struct {
		TargetBotID        string   `json:"target_bot_id"`
		Nickname           string   `json:"nickname"`
		GrantedPermissions []string `json:"granted_permissions"`
		AutoUpdate         bool     `json:"auto_update"`
	}
	if err := readBody(w, r, &in); err != nil {
		apiError(w, errInvalid)
		return
	}
	if code := marketplaceInstallBoundary(listing.Manifest, in.GrantedPermissions, in.AutoUpdate); code != "" {
		writeError(w, http.StatusConflict, code, "Configure conexões e permissões separadamente; a instalação não concede acesso nem atualizações automáticas.")
		return
	}

	ctx := r.Context()
	staged, err := prepareMarketplaceSkills(listing)
	if err != nil {
		apiError(w, err)
		return
	}
	in.TargetBotID = strings.TrimSpace(in.TargetBotID)
	if in.TargetBotID == "workspace" {
		in.TargetBotID = ""
	}
	isTemplate := listing.Manifest.Template != nil && (listing.Kind == "template" || listing.Kind == "agent")
	if isTemplate && in.TargetBotID != "" {
		apiError(w, errInvalid)
		return
	}
	var nickname string
	if isTemplate {
		preferred := in.Nickname
		if preferred == "" {
			preferred = listing.Manifest.Template.Nickname
		}
		nickname = a.allocateUniqueNickname(ctx, who.workspace, preferred)
	}
	tx, err := a.db.pool.Begin(ctx)
	if err != nil {
		apiError(w, err)
		return
	}
	defer tx.Rollback(ctx)
	if _, err = tx.Exec(ctx, "SELECT id FROM bot_workspaces WHERE id=$1 FOR UPDATE", who.workspace); err != nil {
		apiError(w, err)
		return
	}
	// Lock and revalidate the listing before any imported content is saved.
	var rawManifest []byte
	var currentVersion, currentSlug, currentKind string
	err = tx.QueryRow(ctx, `SELECT manifest,version,slug,kind FROM bot_marketplace_listings
 WHERE id=$1 AND published=true AND price_cents=0
 AND (visibility IN ('public','unlisted') OR workspace_id=$2 OR workspace_id='') FOR UPDATE`, listing.ID, who.workspace).
		Scan(&rawManifest, &currentVersion, &currentSlug, &currentKind)
	var currentManifest marketplace.ListingManifest
	if err != nil || json.Unmarshal(rawManifest, &currentManifest) != nil ||
		currentVersion != listing.Version || currentSlug != listing.Slug || currentKind != listing.Kind ||
		!reflect.DeepEqual(currentManifest, listing.Manifest) {
		apiError(w, errConflict)
		return
	}

	if in.TargetBotID != "" {
		var id string
		if err = tx.QueryRow(ctx, "SELECT id FROM bots WHERE workspace_id=$1 AND id=$2 FOR UPDATE", who.workspace, in.TargetBotID).Scan(&id); err != nil {
			apiError(w, errInvalid)
			return
		}
	}

	var installedBot *Bot
	installedSkills := []Skill{}
	lockedHashes := map[string]string{}

	if isTemplate {
		tpl := listing.Manifest.Template
		savedBot, err := a.saveBotTx(ctx, tx, who, Bot{
			Name: tpl.Name, Nickname: nickname, Role: tpl.Role, Instructions: tpl.Instructions,
			Capabilities: tpl.Capabilities, Responsibilities: tpl.Responsibilities,
			Personality: filterValidPersonalities(tpl.Personality),
			ProviderID:  tpl.DefaultProvider, ModelID: tpl.DefaultModel,
			Status: "paused", AutonomyMode: "supervised",
		}, nil)
		if err != nil {
			apiError(w, err)
			return
		}
		installedBot = &savedBot
		if in.TargetBotID == "" {
			in.TargetBotID = savedBot.ID
		}
	}

	var skillIDs []string
	for _, sk := range staged {
		sk.BotID = in.TargetBotID
		saved, err := insertMarketplaceSkillTx(ctx, tx, who, sk)
		if err != nil {
			apiError(w, err)
			return
		}
		lockedHashes[saved.Name] = saved.ContentHash
		installedSkills = append(installedSkills, saved)
		skillIDs = append(skillIDs, saved.ID)
	}

	if listing.Kind == "skill_pack" || len(skillIDs) > 0 {
		skillIDsJSON, _ := json.Marshal(skillIDs)
		lockedJSON, _ := json.Marshal(lockedHashes)
		packID := newID("pack")
		_, err = tx.Exec(ctx, `
INSERT INTO bot_skill_packs(workspace_id,id,slug,name,source_url,version,skill_ids,checksum,locked_hashes)
VALUES($1,$2,$3,$4,$5,$6,$7::jsonb,$8,$9::jsonb)`,
			who.workspace, packID, listing.Slug, listing.Title, listing.ShareURL, listing.Version, string(skillIDsJSON), listing.Version, string(lockedJSON))
		if err != nil {
			apiError(w, err)
			return
		}
	}

	permsJSON := []byte("[]")
	lockedJSON, _ := json.Marshal(lockedHashes)
	installID := newID("inst")
	_, err = tx.Exec(ctx, `
INSERT INTO bot_marketplace_installs(workspace_id,id,listing_id,target_bot_id,installed_version,granted_permissions,local_modified,content_hash,auto_update)
VALUES($1,$2,$3,$4,$5,$6::jsonb,false,$7,$8)`,
		who.workspace, installID, listing.ID, in.TargetBotID, listing.Version, string(permsJSON), string(lockedJSON), in.AutoUpdate)
	if err != nil {
		apiError(w, err)
		return
	}
	tag, err := tx.Exec(ctx, `UPDATE bot_marketplace_listings SET install_count=install_count+1,updated_at=now() WHERE id=$1 AND published=true AND price_cents=0 AND version=$2`, listing.ID, listing.Version)
	if err != nil {
		apiError(w, err)
		return
	}
	if tag.RowsAffected() != 1 {
		apiError(w, errConflict)
		return
	}
	if err = tx.Commit(ctx); err != nil {
		apiError(w, err)
		return
	}
	a.emitWorkspaceWake(ctx, who.workspace, "", map[string]any{"marketplace_installed": listing.Slug})

	writeJSON(w, http.StatusOK, map[string]any{
		"install_id":          installID,
		"listing_slug":        listing.Slug,
		"installed_bot":       installedBot,
		"installed_skills":    installedSkills,
		"installed_plugin_id": "",
		"granted_permissions": []string{},
	})
}

func (a *application) marketplaceInstallsListHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	rows, err := a.db.pool.Query(r.Context(), `
SELECT i.id,i.listing_id,COALESCE(l.slug,''),COALESCE(l.title,i.listing_id),COALESCE(l.kind,''),COALESCE(l.version,i.installed_version),
       i.target_bot_id,i.installed_version,i.granted_permissions,i.local_modified,i.auto_update,i.installed_at
FROM bot_marketplace_installs i
LEFT JOIN bot_marketplace_listings l ON l.id=i.listing_id
WHERE i.workspace_id=$1 ORDER BY i.installed_at DESC LIMIT 200`, who.workspace)
	if err != nil {
		apiError(w, err)
		return
	}
	defer rows.Close()
	type installView struct {
		ID                 string    `json:"id"`
		ListingID          string    `json:"listing_id"`
		Slug               string    `json:"slug"`
		Title              string    `json:"title"`
		Kind               string    `json:"kind"`
		LatestVersion      string    `json:"latest_version"`
		TargetBotID        string    `json:"target_bot_id"`
		InstalledVersion   string    `json:"installed_version"`
		GrantedPermissions []string  `json:"granted_permissions"`
		LocalModified      bool      `json:"local_modified"`
		AutoUpdate         bool      `json:"auto_update"`
		InstalledAt        time.Time `json:"installed_at"`
	}
	out := []installView{}
	for rows.Next() {
		var v installView
		var permsRaw []byte
		if rows.Scan(&v.ID, &v.ListingID, &v.Slug, &v.Title, &v.Kind, &v.LatestVersion, &v.TargetBotID, &v.InstalledVersion, &permsRaw, &v.LocalModified, &v.AutoUpdate, &v.InstalledAt) == nil {
			_ = json.Unmarshal(permsRaw, &v.GrantedPermissions)
			out = append(out, v)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"installs": out})
}

func (a *application) marketplaceInstallUpdateHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	// No force or version change is accepted until an atomic reviewed update flow exists.
	writeError(w, http.StatusConflict, "MARKETPLACE_UPDATE_REVIEW_REQUIRED", "Atualizações de pacotes exigem revisão manual; conteúdo local não será sobrescrito.")
}

func (a *application) openDeepLinkHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	kind := strings.ToLower(strings.TrimSpace(r.PathValue("kind")))
	id := strings.TrimSpace(r.PathValue("id"))
	switch kind {
	case "marketplace", "app", "template":
		item, err := a.findMarketplaceListing(r.Context(), who.workspace, id)
		if err != nil {
			writeError(w, http.StatusNotFound, "DEEPLINK_NOT_FOUND", "Destino do deep link não encontrado.")
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"kind": "marketplace", "target_view": "marketplace", "item": item})
	case "agent", "bot":
		writeJSON(w, http.StatusOK, map[string]any{"kind": "agent", "target_view": "chat", "channel_id": id})
	case "skill":
		writeJSON(w, http.StatusOK, map[string]any{"kind": "skill", "target_view": "skills", "skill_id": id})
	case "workflow":
		writeJSON(w, http.StatusOK, map[string]any{"kind": "workflow", "target_view": "workflows", "workflow_id": id})
	default:
		apiError(w, errInvalid)
	}
}

func (a *application) skillPacksListHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	rows, err := a.db.pool.Query(r.Context(), `
SELECT id,slug,name,source_url,version,skill_ids,checksum,locked_hashes,created_at,updated_at
FROM bot_skill_packs WHERE workspace_id=$1 ORDER BY updated_at DESC`, who.workspace)
	if err != nil {
		apiError(w, err)
		return
	}
	defer rows.Close()
	packs := []map[string]any{}
	for rows.Next() {
		var id, slug, name, src, ver, sum string
		var idsRaw, locksRaw []byte
		var created, updated time.Time
		if rows.Scan(&id, &slug, &name, &src, &ver, &idsRaw, &sum, &locksRaw, &created, &updated) == nil {
			var skillIDs []string
			var locks map[string]string
			_ = json.Unmarshal(idsRaw, &skillIDs)
			_ = json.Unmarshal(locksRaw, &locks)
			packs = append(packs, map[string]any{
				"id": id, "slug": slug, "name": name, "source_url": src, "version": ver,
				"skill_ids": skillIDs, "checksum": sum, "locked_hashes": locks, "created_at": created, "updated_at": updated,
			})
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"skill_packs": packs})
}

func (a *application) skillPackSaveHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	var in struct {
		ID        string                  `json:"id"`
		Slug      string                  `json:"slug"`
		Name      string                  `json:"name"`
		SourceURL string                  `json:"source_url"`
		Version   string                  `json:"version"`
		BotID     string                  `json:"bot_id"`
		Skills    []marketplace.SkillSpec `json:"skills"`
	}
	if err := readBody(w, r, &in); err != nil || strings.TrimSpace(in.Name) == "" || len(in.Skills) == 0 {
		apiError(w, errInvalid)
		return
	}
	id := strings.TrimSpace(in.ID)
	if id == "" {
		id = newID("pack")
	}
	if in.Version == "" {
		in.Version = "1.0.0"
	}
	locks := map[string]string{}
	var skillIDs []string
	for _, sk := range in.Skills {
		h := marketplace.DigestSkill(sk.Name, sk.Description, sk.Procedure)
		locks[sk.Name] = h
		saved, err := a.saveSkill(r.Context(), who, Skill{
			BotID:         in.BotID,
			Name:          sk.Name,
			Description:   sk.Description,
			Procedure:     sk.Procedure,
			SourceKind:    "imported",
			SourceRef:     in.SourceURL,
			SourceVersion: in.Version,
			TrustLevel:    "verified",
			ContentHash:   h,
			Enabled:       true,
		}, task{})
		if err != nil {
			apiError(w, err)
			return
		}
		skillIDs = append(skillIDs, saved.ID)
	}
	skillIDsJSON, _ := json.Marshal(skillIDs)
	locksJSON, _ := json.Marshal(locks)
	_, err := a.db.pool.Exec(r.Context(), `
INSERT INTO bot_skill_packs(workspace_id,id,slug,name,source_url,version,skill_ids,checksum,locked_hashes)
VALUES($1,$2,$3,$4,$5,$6,$7::jsonb,$6,$8::jsonb)
ON CONFLICT(workspace_id,id) DO UPDATE SET version=EXCLUDED.version,skill_ids=EXCLUDED.skill_ids,checksum=EXCLUDED.checksum,locked_hashes=EXCLUDED.locked_hashes,updated_at=now()`,
		who.workspace, id, in.Slug, strings.TrimSpace(in.Name), in.SourceURL, in.Version, string(skillIDsJSON), string(locksJSON))
	if err != nil {
		apiError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"id": id, "name": in.Name, "version": in.Version, "skill_ids": skillIDs})
}

func (a *application) skillPackUpdateHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	id := strings.TrimSpace(r.PathValue("id"))
	var in struct {
		Force   bool                    `json:"force"`
		Version string                  `json:"version"`
		BotID   string                  `json:"bot_id"`
		Skills  []marketplace.SkillSpec `json:"skills"`
	}
	if err := readBody(w, r, &in); err != nil {
		apiError(w, errInvalid)
		return
	}
	var locksRaw []byte
	if err := a.db.pool.QueryRow(r.Context(), `SELECT locked_hashes FROM bot_skill_packs WHERE workspace_id=$1 AND id=$2`, who.workspace, id).Scan(&locksRaw); err != nil {
		writeError(w, http.StatusNotFound, "PACK_NOT_FOUND", "Skill pack não encontrado.")
		return
	}
	locked := map[string]string{}
	_ = json.Unmarshal(locksRaw, &locked)
	current := map[string]string{}
	for _, sk := range in.Skills {
		var name, desc, proc string
		if e := a.db.pool.QueryRow(r.Context(), `SELECT name,description,procedure FROM bot_skills WHERE workspace_id=$1 AND bot_id=$2 AND name=$3`,
			who.workspace, in.BotID, sk.Name).Scan(&name, &desc, &proc); e == nil {
			current[sk.Name] = marketplace.DigestSkill(name, desc, proc)
		}
	}
	chk := marketplace.CheckPackUpdate(locked, current, in.Skills)
	if !chk.SafeToUpdate && !in.Force {
		writeJSON(w, http.StatusConflict, map[string]any{
			"error": map[string]string{
				"code":    "LOCAL_MODIFICATION_PROTECTED",
				"message": "Pack protegido contra sobrescrita de skills alteradas localmente: " + strings.Join(chk.ModifiedSkills, ", "),
			},
			"modified_skills": chk.ModifiedSkills,
		})
		return
	}
	newLocks := map[string]string{}
	var skillIDs []string
	for _, sk := range in.Skills {
		h := marketplace.DigestSkill(sk.Name, sk.Description, sk.Procedure)
		newLocks[sk.Name] = h
		saved, err := a.saveSkill(r.Context(), who, Skill{
			BotID:         in.BotID,
			Name:          sk.Name,
			Description:   sk.Description,
			Procedure:     sk.Procedure,
			SourceKind:    "imported",
			SourceVersion: in.Version,
			TrustLevel:    "verified",
			ContentHash:   h,
			Enabled:       true,
		}, task{})
		if err == nil {
			skillIDs = append(skillIDs, saved.ID)
		}
	}
	skillIDsJSON, _ := json.Marshal(skillIDs)
	locksJSON, _ := json.Marshal(newLocks)
	_, _ = a.db.pool.Exec(r.Context(), `UPDATE bot_skill_packs SET version=COALESCE(NULLIF($3,''),version),skill_ids=$4::jsonb,locked_hashes=$5::jsonb,updated_at=now() WHERE workspace_id=$1 AND id=$2`,
		who.workspace, id, in.Version, string(skillIDsJSON), string(locksJSON))
	writeJSON(w, http.StatusOK, map[string]any{"updated": true, "check": chk})
}

func extractZipPayloadFromRequest(r *http.Request) ([]byte, string, string, error) {
	ct := r.Header.Get("Content-Type")
	if strings.HasPrefix(ct, "multipart/form-data") {
		if err := r.ParseMultipartForm(marketplace.MaxZipUploadBytes); err != nil {
			return nil, "", "", err
		}
		file, _, err := r.FormFile("file")
		if err != nil {
			return nil, "", "", err
		}
		defer file.Close()
		raw, err := io.ReadAll(io.LimitReader(file, marketplace.MaxZipUploadBytes+1))
		return raw, r.FormValue("nickname"), r.FormValue("provider_id"), err
	}
	var body struct {
		ZipBase64  string `json:"zip_base64"`
		Nickname   string `json:"nickname"`
		ProviderID string `json:"provider_id"`
	}
	dec := json.NewDecoder(io.LimitReader(r.Body, 40<<20))
	if err := dec.Decode(&body); err != nil {
		return nil, "", "", err
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(body.ZipBase64))
	return raw, body.Nickname, body.ProviderID, err
}

func (a *application) importGrokZipHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	rawZip, overrideNick, providerID, err := extractZipPayloadFromRequest(r)
	if err != nil || len(rawZip) == 0 {
		writeError(w, http.StatusBadRequest, "INVALID_ZIP_REQUEST", "Envie um arquivo .zip válido.")
		return
	}
	parsed, err := marketplace.ParseGrokBotZip(rawZip)
	if err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_GROK_ZIP", err.Error())
		return
	}
	nick := parsed.Nickname
	if strings.TrimSpace(overrideNick) != "" {
		nick = overrideNick
	}
	savedBot, err := a.saveBot(r.Context(), who, Bot{
		Name:             parsed.Name,
		Nickname:         a.allocateUniqueNickname(r.Context(), who.workspace, nick),
		Role:             parsed.Role,
		Instructions:     parsed.Instructions,
		Memory:           parsed.Memory,
		Capabilities:     parsed.Capabilities,
		Responsibilities: parsed.Responsibilities,
		Personality:      filterValidPersonalities(parsed.Personality),
		ProviderID:       providerID,
		ModelID:          parsed.ModelID,
		Status:           "active",
		AutonomyMode:     "autonomous",
	})
	if err != nil {
		apiError(w, err)
		return
	}
	var importedSkills []Skill
	for _, sk := range parsed.Skills {
		savedSk, sErr := a.saveSkill(r.Context(), who, Skill{
			BotID:         savedBot.ID,
			Name:          sk.Name,
			Description:   sk.Description,
			Procedure:     sk.Procedure,
			SourceKind:    "imported",
			SourceRef:     "grok-bot-zip://" + savedBot.Nickname,
			SourceVersion: "1.0.0",
			TrustLevel:    "community",
			Enabled:       true,
		}, task{})
		if sErr == nil {
			importedSkills = append(importedSkills, savedSk)
		}
	}
	a.emitWorkspaceWake(r.Context(), who.workspace, "", map[string]any{"grok_imported": savedBot.ID})
	writeJSON(w, http.StatusCreated, map[string]any{
		"bot":      savedBot,
		"skills":   importedSkills,
		"warnings": parsed.Warnings,
	})
}

func (a *application) instanceExportHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	var in struct {
		IncludeHistory bool   `json:"include_history"`
		Format         string `json:"format"`
	}
	_ = readBody(w, r, &in)
	ctx := r.Context()

	bundle := marketplace.InstanceBundle{
		FormatVersion:   "ciatto-instance/v3",
		ExportedAt:      time.Now().UTC(),
		SourceWorkspace: who.workspace,
		IncludeHistory:  in.IncludeHistory,
	}

	bots, _ := a.bots(ctx, who.workspace)
	for _, b := range bots {
		raw, _ := json.Marshal(b)
		var m map[string]any
		_ = json.Unmarshal(raw, &m)
		bundle.Bots = append(bundle.Bots, m)
	}

	skills, _ := a.skills(ctx, who.workspace)
	for _, s := range skills {
		raw, _ := json.Marshal(s)
		var m map[string]any
		_ = json.Unmarshal(raw, &m)
		bundle.Skills = append(bundle.Skills, m)
	}

	wfs, _ := a.listWorkflows(ctx, who.workspace, "", "http")
	for _, wf := range wfs {
		raw, _ := json.Marshal(wf)
		var m map[string]any
		_ = json.Unmarshal(raw, &m)
		bundle.Workflows = append(bundle.Workflows, m)
	}

	plugs, _ := a.plugins(ctx, who.workspace)
	for _, p := range plugs {
		bundle.PluginsMetadata = append(bundle.PluginsMetadata, map[string]any{
			"id": p.ID, "name": p.Name, "endpoint": p.Endpoint, "auth_type": p.AuthType, "tools": p.Tools,
		})
	}

	wsSettings := a.loadWorkspaceSettings(ctx, who.workspace)
	rawSettings, _ := json.Marshal(wsSettings)
	_ = json.Unmarshal(rawSettings, &bundle.Settings)

	if in.IncludeHistory {
		rows, err := a.db.pool.Query(ctx, `SELECT id,channel_id,thread_id,sender_id,sender_name,role,content,status,created_at FROM bot_messages WHERE workspace_id=$1 AND deleted_at IS NULL ORDER BY seq DESC LIMIT 2000`, who.workspace)
		if err == nil {
			defer rows.Close()
			for rows.Next() {
				var id, ch, th, sid, sname, role, content, st string
				var at time.Time
				if rows.Scan(&id, &ch, &th, &sid, &sname, &role, &content, &st, &at) == nil {
					bundle.Messages = append(bundle.Messages, map[string]any{
						"id": id, "channel_id": ch, "thread_id": th, "sender_id": sid, "sender_name": sname, "role": role, "content": content, "status": st, "created_at": at,
					})
				}
			}
		}
	}

	zipBytes, err := marketplace.ExportInstanceZip(bundle)
	if err != nil {
		apiError(w, err)
		return
	}
	if strings.EqualFold(in.Format, "json") || r.URL.Query().Get("format") == "json" {
		writeJSON(w, http.StatusOK, map[string]any{
			"file_name":       fmt.Sprintf("ciatto-instance-%s.zip", who.workspace),
			"include_history": in.IncludeHistory,
			"bot_count":       len(bundle.Bots),
			"skill_count":     len(bundle.Skills),
			"message_count":   len(bundle.Messages),
			"zip_base64":      base64.StdEncoding.EncodeToString(zipBytes),
		})
		return
	}
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="ciatto-instance-%s.zip"`, who.workspace))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(zipBytes)
}

func (a *application) instanceImportHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	rawZip, _, _, err := extractZipPayloadFromRequest(r)
	if err != nil || len(rawZip) == 0 {
		writeError(w, http.StatusBadRequest, "INVALID_ZIP", "Envie um arquivo ZIP de instância válido.")
		return
	}
	bundle, err := marketplace.ImportInstanceZip(rawZip)
	if err != nil {
		writeError(w, http.StatusBadRequest, "INSTANCE_IMPORT_FAILED", err.Error())
		return
	}
	ctx := r.Context()
	importedBots := 0
	botNickMap := map[string]string{}
	for _, bm := range bundle.Bots {
		raw, _ := json.Marshal(bm)
		var b Bot
		if json.Unmarshal(raw, &b) != nil || b.Name == "" {
			continue
		}
		origID := b.ID
		b.ID = ""
		b.Revision = 0
		b.Personality = filterValidPersonalities(b.Personality)
		b.Nickname = a.allocateUniqueNickname(ctx, who.workspace, b.Nickname)
		saved, err := a.saveBot(ctx, who, b)
		if err == nil {
			importedBots++
			if origID != "" {
				botNickMap[origID] = saved.ID
			}
		}
	}
	importedSkills := 0
	for _, sm := range bundle.Skills {
		raw, _ := json.Marshal(sm)
		var s Skill
		if json.Unmarshal(raw, &s) != nil || s.Name == "" || s.Procedure == "" {
			continue
		}
		s.ID = ""
		if mapped, ok := botNickMap[s.BotID]; ok {
			s.BotID = mapped
		} else {
			s.BotID = ""
		}
		if _, err := a.saveSkill(ctx, who, s, task{}); err == nil {
			importedSkills++
		}
	}
	importedMessages := 0
	if bundle.IncludeHistory {
		for _, mm := range bundle.Messages {
			content, _ := mm["content"].(string)
			role, _ := mm["role"].(string)
			ch, _ := mm["channel_id"].(string)
			if mapped, ok := botNickMap[ch]; ok {
				ch = mapped
			}
			if content == "" || ch == "" {
				continue
			}
			if role == "" {
				role = "bot"
			}
			sname, _ := mm["sender_name"].(string)
			if _, err := a.db.pool.Exec(ctx, `
INSERT INTO bot_messages(workspace_id,id,channel_id,thread_id,sender_id,sender_name,role,content,status,task_id)
VALUES($1,$2,$3,'main',$4,$5,$6,$7,'complete','')`,
				who.workspace, newID("impmsg"), ch, role, sname, role, content); err == nil {
				importedMessages++
			}
		}
	}
	a.emitWorkspaceWake(ctx, who.workspace, "", map[string]any{"instance_imported": true})
	writeJSON(w, http.StatusOK, map[string]any{
		"imported":          true,
		"source_workspace":  bundle.SourceWorkspace,
		"imported_bots":     importedBots,
		"imported_skills":   importedSkills,
		"imported_messages": importedMessages,
	})
}
