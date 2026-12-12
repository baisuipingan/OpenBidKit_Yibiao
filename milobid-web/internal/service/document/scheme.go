package document

import (
	"context"
	"github.com/jackc/pgx/v5"
	"milobid-web/internal/service"
	"milobid-web/internal/store"
)

// Restore only document-local columns. Analysis and lot selection belong to the project.
func restoreScheme(ctx context.Context, tx pgx.Tx, doc store.BidDocument, snap OutlineSnapshot) error {
	cfg := snap.Config
	if cfg == nil {
		mode := "response-file"
		if doc.DocType == DocTypeTechnicalPlan {
			mode = "standalone-technical"
		}
		if doc.DocType == DocTypeBusinessResponse {
			mode = "standalone-business"
		}
		cfg = &store.TechnicalPlanGenerationConfig{
			OutlineMode: mode, OutlineExpansionMode: "ai-complement", ExportTemplateScope: "ai-only",
			UseAiImages: true, UseHtmlImages: true, UseMermaidImages: true, TableRequirement: "heavy", ImageQuantity: 30,
			UseSingleImageLayout: true, UseImageTextLayout: true, UseThreeImagesLayout: true, UseFourImagesLayout: true,
		}
		if len(snap.Nodes) > 0 {
			// A pre-upgrade snapshot did not persist the generation settings.
			if err := tx.QueryRow(ctx, `SELECT outline_mode,export_template_id,export_template_scope,minimum_words,maximum_words,section_words FROM technical_plan_generation_config WHERE tenant_id=$1 AND project_id=$2`, doc.TenantID, doc.ProjectID).Scan(&cfg.OutlineMode, &cfg.ExportTemplateID, &cfg.ExportTemplateScope, &cfg.MinimumWords, &cfg.MaximumWords, &cfg.SectionWords); err != nil {
				return err
			}
		}
	}
	if doc.TargetPages > 0 {
		cfg.MinimumWords, cfg.MaximumWords = service.PageBudget(doc.TargetPages, cfg.SectionWords)
	}
	_, err := tx.Exec(ctx, `UPDATE technical_plan_generation_config SET
 outline_mode=$3, outline_expansion_mode=$4, minimum_words=$5,maximum_words=$6,section_words=$7,
 export_template_id=$8,export_template_scope=$9,use_ai_images=$10,use_mermaid_images=$11,use_html_images=$12,
 table_requirement=$13,image_quantity=$14,layout_check=$15,use_single_image_layout=$16,use_image_text_layout=$17,
 use_three_images_layout=$18,use_four_images_layout=$19,html_image_optimization=$20,word_count_repair=$21
 WHERE tenant_id=$1 AND project_id=$2`, doc.TenantID, doc.ProjectID, cfg.OutlineMode, cfg.OutlineExpansionMode,
		cfg.MinimumWords, cfg.MaximumWords, cfg.SectionWords, cfg.ExportTemplateID, cfg.ExportTemplateScope,
		cfg.UseAiImages, cfg.UseMermaidImages, cfg.UseHtmlImages, cfg.TableRequirement, cfg.ImageQuantity, cfg.LayoutCheck,
		cfg.UseSingleImageLayout, cfg.UseImageTextLayout, cfg.UseThreeImagesLayout, cfg.UseFourImagesLayout, cfg.HtmlImageOptimization, cfg.WordCountRepair)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `UPDATE technical_plan_meta SET reference_knowledge_document_ids=$3 WHERE tenant_id=$1 AND project_id=$2`, doc.TenantID, doc.ProjectID, append([]string{}, snap.Knowledge...))
	return err
}
