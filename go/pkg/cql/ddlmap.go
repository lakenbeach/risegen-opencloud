package cql

// Code generated from the frozen Python DDL in backend/db/schema.py (identical to
// contracts/cql-schema.cql) by executing the authoritative _colunas_de/_chave_de
// extraction with the engageriseapp venv. DO NOT EDIT BY HAND.
// Generator command recorded in expressions_test.go: TestDDLMapCensus.

type ddlTabela struct {
	Columns    []string
	Partition  []string
	Clustering []string
}

var ddlCongelado = map[string]ddlTabela{
	"engagerise_affiliate_settings": {
		Columns:    []string{"portfolio_id", "updated_at", "attrs"},
		Partition:  []string{"portfolio_id"},
		Clustering: []string{},
	},
	"engagerise_api_keys": {
		Columns:    []string{"user_email", "key_id", "key_hash", "created_at", "revoked_at", "attrs"},
		Partition:  []string{"user_email"},
		Clustering: []string{"key_id"},
	},
	"engagerise_attributions": {
		Columns:    []string{"portfolio_id", "attribution_key", "created_at", "settled_at", "attrs"},
		Partition:  []string{"portfolio_id"},
		Clustering: []string{"attribution_key"},
	},
	"engagerise_brand_profiles": {
		Columns:    []string{"portfolio_id", "profile_sk", "updated_at", "attrs"},
		Partition:  []string{"portfolio_id"},
		Clustering: []string{"profile_sk"},
	},
	"engagerise_campaign_mentions": {
		Columns:    []string{"campaign_id", "mention_sk", "posted_at", "story_url", "mention_content_url", "attrs"},
		Partition:  []string{"campaign_id"},
		Clustering: []string{"mention_sk"},
	},
	"engagerise_campaign_posts": {
		Columns:    []string{"campaign_id", "post_id", "published_at", "attrs"},
		Partition:  []string{"campaign_id"},
		Clustering: []string{"post_id"},
	},
	"engagerise_campaigns": {
		Columns:    []string{"user_email", "campaign_id", "status", "realtime_autoreply_enabled", "mention_monitoring_enabled", "created_at", "attrs"},
		Partition:  []string{"user_email"},
		Clustering: []string{"campaign_id"},
	},
	"engagerise_campaigns_by_flag": {
		Columns:    []string{"flag", "user_email", "campaign_id"},
		Partition:  []string{"flag"},
		Clustering: []string{"user_email", "campaign_id"},
	},
	"engagerise_canonical_profiles": {
		Columns:    []string{"portfolio_id", "profile_sk", "updated_at", "attrs"},
		Partition:  []string{"portfolio_id"},
		Clustering: []string{"profile_sk"},
	},
	"engagerise_catalog_items": {
		Columns:    []string{"portfolio_id", "item_key", "updated_at", "attrs"},
		Partition:  []string{"portfolio_id"},
		Clustering: []string{"item_key"},
	},
	"engagerise_comment_replies": {
		Columns:    []string{"post_id", "comment_id", "expires_at", "attrs"},
		Partition:  []string{"post_id"},
		Clustering: []string{"comment_id"},
	},
	"engagerise_content_by_status": {
		Columns:    []string{"status", "scheduled_at", "portfolio_id", "content_sk"},
		Partition:  []string{"status"},
		Clustering: []string{"scheduled_at", "portfolio_id", "content_sk"},
	},
	"engagerise_content_items": {
		Columns:    []string{"portfolio_id", "content_sk", "status", "scheduled_at", "attrs"},
		Partition:  []string{"portfolio_id"},
		Clustering: []string{"content_sk"},
	},
	"engagerise_content_schedules": {
		Columns:    []string{"portfolio_id", "schedule_id", "status", "enabled", "scheduled_at", "updated_at", "attrs"},
		Partition:  []string{"portfolio_id"},
		Clustering: []string{"schedule_id"},
	},
	"engagerise_content_schedules_enabled": {
		Columns:    []string{"portfolio_id", "schedule_id", "scheduled_at"},
		Partition:  []string{"portfolio_id"},
		Clustering: []string{"schedule_id"},
	},
	"engagerise_counters": {
		Columns:    []string{"counter_scope", "counter_name", "value"},
		Partition:  []string{"counter_scope"},
		Clustering: []string{"counter_name"},
	},
	"engagerise_fiscal_certificates": {
		Columns:    []string{"user_email", "cnpj", "pfx_enc", "attrs"},
		Partition:  []string{"user_email"},
		Clustering: []string{"cnpj"},
	},
	"engagerise_fiscal_events": {
		Columns:    []string{"user_email", "invoice_sk", "tp_evento", "seq", "status", "c_stat", "x_motivo", "n_prot", "xml_key", "created_at"},
		Partition:  []string{"user_email"},
		Clustering: []string{"invoice_sk", "tp_evento", "seq"},
	},
	"engagerise_fiscal_guard": {
		Columns:    []string{"user_email", "sk_kind", "sk_body", "status", "xml_key", "updated_at", "attrs"},
		Partition:  []string{"user_email"},
		Clustering: []string{"sk_kind", "sk_body"},
	},
	"engagerise_fiscal_invoices": {
		Columns:    []string{"user_email", "sk_kind", "sk_value", "status", "updated_at", "cnpj", "xml_key", "attrs"},
		Partition:  []string{"user_email"},
		Clustering: []string{"sk_kind", "sk_value"},
	},
	"engagerise_fiscal_orders": {
		Columns:    []string{"user_email", "channel", "external_id", "invoice_sk", "movement_refs", "equivalence_key", "attrs"},
		Partition:  []string{"user_email"},
		Clustering: []string{"channel", "external_id"},
	},
	"engagerise_fiscal_product_profiles": {
		Columns:    []string{"user_email", "product_ref", "attrs"},
		Partition:  []string{"user_email"},
		Clustering: []string{"product_ref"},
	},
	"engagerise_fiscal_series": {
		Columns:    []string{"user_email", "issuer_cnpj", "series", "environment", "next_number", "cursor", "last_issued", "gaps", "attrs"},
		Partition:  []string{"user_email"},
		Clustering: []string{"issuer_cnpj", "series", "environment"},
	},
	"engagerise_fiscal_stock_locations": {
		Columns:    []string{"user_email", "location_id", "name", "kind", "attrs"},
		Partition:  []string{"user_email"},
		Clustering: []string{"location_id"},
	},
	"engagerise_fiscal_stock_movements": {
		Columns:    []string{"user_email", "sku", "location_id", "iso_ts", "uuid8", "quantity", "movement_type", "source_ref", "created_at", "attrs"},
		Partition:  []string{"user_email"},
		Clustering: []string{"sku", "location_id", "iso_ts", "uuid8"},
	},
	"engagerise_fiscal_suppliers": {
		Columns:    []string{"user_email", "cnpj", "name", "attrs"},
		Partition:  []string{"user_email"},
		Clustering: []string{"cnpj"},
	},
	"engagerise_integrations": {
		Columns:    []string{"portfolio_id", "integration_sk", "updated_at", "attrs"},
		Partition:  []string{"portfolio_id"},
		Clustering: []string{"integration_sk"},
	},
	"engagerise_media_assets": {
		Columns:    []string{"portfolio_id", "asset_sk", "created_at", "attrs"},
		Partition:  []string{"portfolio_id"},
		Clustering: []string{"asset_sk"},
	},
	"engagerise_migrations": {
		Columns:    []string{"migration_id", "applied_at", "checksum", "attrs"},
		Partition:  []string{"migration_id"},
		Clustering: []string{},
	},
	"engagerise_oauth_codes": {
		Columns:    []string{"code_hash", "expires_at", "consumed_at", "attrs"},
		Partition:  []string{"code_hash"},
		Clustering: []string{},
	},
	"engagerise_oauth_tokens": {
		Columns:    []string{"token_hash", "expires_at", "rotated_at", "attrs"},
		Partition:  []string{"token_hash"},
		Clustering: []string{},
	},
	"engagerise_partners": {
		Columns:    []string{"portfolio_id", "code", "created_at", "attrs"},
		Partition:  []string{"portfolio_id"},
		Clustering: []string{"code"},
	},
	"engagerise_portfolio_links": {
		Columns:    []string{"portfolio_id", "link_sk", "link_ref", "attrs"},
		Partition:  []string{"portfolio_id"},
		Clustering: []string{"link_sk"},
	},
	"engagerise_portfolios": {
		Columns:    []string{"user_email", "portfolio_id", "created_at", "attrs"},
		Partition:  []string{"user_email"},
		Clustering: []string{"portfolio_id"},
	},
	"engagerise_post_config": {
		Columns:    []string{"shortcode", "updated_at", "attrs"},
		Partition:  []string{"shortcode"},
		Clustering: []string{},
	},
	"engagerise_product_mappings": {
		Columns:    []string{"edge_id", "source_item_key", "updated_at", "attrs"},
		Partition:  []string{"edge_id"},
		Clustering: []string{"source_item_key"},
	},
	"engagerise_provider_connections": {
		Columns:    []string{"portfolio_id", "provider_id", "status", "updated_at", "attrs"},
		Partition:  []string{"portfolio_id"},
		Clustering: []string{"provider_id"},
	},
	"engagerise_publications": {
		Columns:    []string{"portfolio_id", "publication_sk", "status", "scheduled_at", "attrs"},
		Partition:  []string{"portfolio_id"},
		Clustering: []string{"publication_sk"},
	},
	"engagerise_publications_by_status": {
		Columns:    []string{"status", "scheduled_at", "portfolio_id", "publication_sk"},
		Partition:  []string{"status"},
		Clustering: []string{"scheduled_at", "portfolio_id", "publication_sk"},
	},
	"engagerise_replication_edges": {
		Columns:    []string{"portfolio_id", "edge_id", "source_ref", "target_ref", "updated_at", "attrs"},
		Partition:  []string{"portfolio_id"},
		Clustering: []string{"edge_id"},
	},
	"engagerise_site_insights": {
		Columns:    []string{"site_id", "insight_sk", "captured_at", "attrs"},
		Partition:  []string{"site_id"},
		Clustering: []string{"insight_sk"},
	},
	"engagerise_sites": {
		Columns:    []string{"portfolio_id", "site_id", "status", "updated_at", "attrs"},
		Partition:  []string{"portfolio_id"},
		Clustering: []string{"site_id"},
	},
	"engagerise_sync_jobs": {
		Columns:    []string{"edge_id", "job_sk", "status", "scheduled_at", "claim_token", "attrs"},
		Partition:  []string{"edge_id"},
		Clustering: []string{"job_sk"},
	},
	"engagerise_sync_jobs_by_status": {
		Columns:    []string{"status", "scheduled_at", "edge_id", "job_sk"},
		Partition:  []string{"status"},
		Clustering: []string{"scheduled_at", "edge_id", "job_sk"},
	},
	"engagerise_sync_runs": {
		Columns:    []string{"edge_id", "run_id", "status", "started_at", "finished_at", "attrs"},
		Partition:  []string{"edge_id"},
		Clustering: []string{"run_id"},
	},
	"engagerise_tiktok_shops": {
		Columns:    []string{"portfolio_id", "shop_cipher", "shop_id", "updated_at", "attrs"},
		Partition:  []string{"portfolio_id"},
		Clustering: []string{"shop_cipher"},
	},
	"engagerise_user_channels": {
		Columns:    []string{"user_email", "channel_key", "channel_username", "status", "updated_at", "attrs"},
		Partition:  []string{"user_email"},
		Clustering: []string{"channel_key"},
	},
	"engagerise_users": {
		Columns:    []string{"email", "created_at", "updated_at", "attrs"},
		Partition:  []string{"email"},
		Clustering: []string{},
	},
	"engagerise_webhook_endpoints": {
		Columns:    []string{"user_email", "endpoint_id", "status", "next_attempt_at", "created_at", "attrs"},
		Partition:  []string{"user_email"},
		Clustering: []string{"endpoint_id"},
	},
	"engagerise_webhook_endpoints_by_retry": {
		Columns:    []string{"retry_scope", "next_attempt_at", "user_email", "endpoint_id"},
		Partition:  []string{"retry_scope"},
		Clustering: []string{"next_attempt_at", "user_email", "endpoint_id"},
	},
	"engagerise_webhook_events": {
		Columns:    []string{"event_id", "entry_id", "received_at", "expires_at", "attrs"},
		Partition:  []string{"event_id"},
		Clustering: []string{},
	},
}
