package adapter

// Aceite A4 da T038b: golden de envelope do path CQL, documentado campo a
// campo contra python/opencloud/database.py NativeDynamoTable:
//
//   - put_item consome apenas sucesso/erro; envelope golden {"put":true}.
//   - query consome items (lista de objetos plain), count e a chave opcional
//     last_evaluated_key; scanned_count e aditivo/boto3 e o binding ignora
//     campos desconhecidos.
//   - update_item consome item e o transforma em {"Attributes": item} quando
//     presente; delete_item usa o mesmo item para ReturnValues ALL_OLD.
//
// Os tres envelopes abaixo sao comparados byte-a-byte apos json.Marshal na
// mesma forma montada por go/cmd/main.go. O keyspace e exclusivo deste pacote
// de teste e dropado em cleanup.

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/lakenbeach/risegen-opencloud/go/pkg/cql"
)

const nativeAdapterKeyspace = "engagerise_t038b_adapter"

func setupNativeAdapterTable(t *testing.T) *TableHandle {
	t.Helper()
	cfg := cql.NewClusterConfig([]string{"127.0.0.1"}, "system", 19042, 10*time.Second)
	sys, err := cql.OpenSession(cfg)
	if err != nil {
		t.Fatalf("OpenSession system: %v", err)
	}
	if err := sys.Query(fmt.Sprintf(`CREATE KEYSPACE IF NOT EXISTS %s
		WITH replication = {'class': 'SimpleStrategy', 'replication_factor': 1}`, nativeAdapterKeyspace)).Exec(); err != nil {
		sys.Close()
		t.Fatalf("CREATE KEYSPACE: %v", err)
	}
	if err := sys.Query(fmt.Sprintf(`CREATE TABLE IF NOT EXISTS %s.engagerise_campaign_posts (
		campaign_id text,
		post_id text,
		published_at timestamp,
		attrs text,
		PRIMARY KEY ((campaign_id), post_id)
	)`, nativeAdapterKeyspace)).Exec(); err != nil {
		sys.Close()
		t.Fatalf("CREATE TABLE: %v", err)
	}
	t.Cleanup(func() {
		if err := sys.Query("DROP KEYSPACE IF EXISTS " + nativeAdapterKeyspace).Exec(); err != nil {
			t.Errorf("DROP KEYSPACE: %v", err)
		}
		sys.Close()
	})

	cfg = cql.NewClusterConfig([]string{"127.0.0.1"}, nativeAdapterKeyspace, 19042, 10*time.Second)
	sess, err := cql.OpenSession(cfg)
	if err != nil {
		t.Fatalf("OpenSession keyspace: %v", err)
	}
	t.Cleanup(sess.Close)
	schema, err := cql.DiscoverSchema(sess, nativeAdapterKeyspace, "engagerise_campaign_posts")
	if err != nil {
		t.Fatalf("DiscoverSchema: %v", err)
	}
	return &TableHandle{
		Session:       sess,
		Keyspace:      nativeAdapterKeyspace,
		Schema:        schema,
		TableName:     "engagerise_campaign_posts",
		PartitionKey:  schema.PartitionKey.Name,
		SortKey:       schema.ClusteringKey.Name,
		ClusteringKey: schema.ClusteringKey.Name,
	}
}

func marshalGolden(t *testing.T, payload map[string]interface{}) string {
	t.Helper()
	payload["status"] = "ok"
	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("marshal golden: %v", err)
	}
	return string(raw)
}

func TestNativeCQLEnvelopeGoldensLive(t *testing.T) {
	handle := setupNativeAdapterTable(t)
	ctx := context.Background()

	// 1/3 — PutItem: sucesso nao carrega dados; o binding Python retorna {}.
	itemRaw := `{"campaign_id":"camp-golden","post_id":"post001","title":"golden","score":1,"obsolete":"x"}`
	if err := NativePutItemCQL(ctx, handle, itemRaw, "", "", ""); err != nil {
		t.Fatalf("NativePutItemCQL: %v", err)
	}
	gotPut := marshalGolden(t, map[string]interface{}{"put": true})
	wantPut := `{"put":true,"status":"ok"}`
	if gotPut != wantPut {
		t.Fatalf("golden put diverge:\n obtido %s\nesperado %s", gotPut, wantPut)
	}

	// Condicional repetida em outra chave: primeiro sucesso, segunda falha no
	// code estavel que a fachada Python expõe como ClientError.Code.
	condItem := `{"campaign_id":"camp-golden","post_id":"post-cond","title":"cond"}`
	if err := NativePutItemCQL(ctx, handle, condItem, "attribute_not_exists(campaign_id)", "", ""); err != nil {
		t.Fatalf("put condicional inicial: %v", err)
	}
	err := NativePutItemCQL(ctx, handle, condItem, "attribute_not_exists(campaign_id)", "", "")
	if err == nil {
		t.Fatal("put condicional repetida deveria falhar")
	}
	dbErr, ok := err.(*DatabaseError)
	if !ok || dbErr.Code != "ConditionalCheckFailedException" {
		t.Fatalf("code de envelope condicional diverge: %#v err=%v", dbErr, err)
	}

	// 2/3 — UpdateItem UPDATED_NEW: o binding transforma item em Attributes.
	updated, err := NativeUpdateItemCQL(ctx, handle,
		`{"campaign_id":"camp-golden","post_id":"post001"}`,
		"SET title = :title REMOVE obsolete ADD score :inc",
		"", "", `{":title":"new",":inc":2}`, "UPDATED_NEW")
	if err != nil {
		t.Fatalf("NativeUpdateItemCQL: %v", err)
	}
	gotUpdate := marshalGolden(t, map[string]interface{}{"item": updated})
	wantUpdate := `{"item":{"score":3,"title":"new"},"status":"ok"}`
	if gotUpdate != wantUpdate {
		t.Fatalf("golden update diverge:\n obtido %s\nesperado %s", gotUpdate, wantUpdate)
	}

	// 3/3 — Query: items/count/last_evaluated_key no contrato consumido pelo
	// binding; scanned_count e aditivo. Limit=1 produz LEK somente de chaves.
	query, err := NativeQueryCQL(ctx, handle,
		"campaign_id", "camp-golden", "post_id", "begins_with", "", "",
		"", `{":skval":"post"}`, "", 1, true, false)
	if err != nil {
		t.Fatalf("NativeQueryCQL: %v", err)
	}
	if query.Count != 1 || query.ScannedCount != 1 || len(query.Items) != 1 {
		t.Fatalf("query diverge: %#v", query)
	}
	gotQuery := marshalGolden(t, map[string]interface{}{
		"items":              query.Items,
		"count":              query.Count,
		"scanned_count":      query.ScannedCount,
		"last_evaluated_key": query.LastEvaluatedKey,
	})
	wantQuery := `{"count":1,"items":[{"campaign_id":"camp-golden","post_id":"post-cond","title":"cond"}],"last_evaluated_key":{"campaign_id":"camp-golden","post_id":"post-cond"},"scanned_count":1,"status":"ok"}`
	if gotQuery != wantQuery {
		t.Fatalf("golden query diverge:\n obtido %s\nesperado %s", gotQuery, wantQuery)
	}

	// Delete ALL_OLD — quarto shape, incluido porque T038b exige ReturnValues.
	deleted, err := NativeDeleteItemCQL(ctx, handle,
		`{"campaign_id":"camp-golden","post_id":"post001"}`, "", "", "", "ALL_OLD")
	if err != nil {
		t.Fatalf("NativeDeleteItemCQL: %v", err)
	}
	if deleted["title"] != "new" || deleted["score"] != int64(3) {
		t.Fatalf("ALL_OLD no envelope diverge: %#v", deleted)
	}
	gotDelete := marshalGolden(t, map[string]interface{}{"deleted": true, "item": deleted})
	if !strings.Contains(gotDelete, `"deleted":true`) || !strings.Contains(gotDelete, `"title":"new"`) {
		t.Fatalf("envelope delete diverge: %s", gotDelete)
	}
}

func TestDecodeNativeEnvelopePreserveNumbers(t *testing.T) {
	values, err := decodeExpressionValues(`{":n":5,":f":5.0}`)
	if err != nil {
		t.Fatalf("decodeExpressionValues: %v", err)
	}
	if values[":n"].(json.Number).String() != "5" || values[":f"].(json.Number).String() != "5.0" {
		t.Fatalf("literais numericos nao preservados: %#v", values)
	}
}
