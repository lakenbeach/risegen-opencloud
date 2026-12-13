package adapter

// Testes do path CQL dos exports genericos: abertura via provider "cql" com
// descoberta de schema, round-trip live contra 127.0.0.1:19042 no keyspace de
// teste engagerise_t037c_ad (criado e dropado pelo proprio teste — nunca nas
// tabelas de contrato do keyspace engagerise) e os erros estaveis
// query_sem_partition_key / identificador_invalido (aceite A5).

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/lakenbeach/risegen-opencloud/go/pkg/cql"
)

func setupCQLTestKeyspace(t *testing.T) {
	t.Helper()
	cfg := cql.NewClusterConfig([]string{"127.0.0.1"}, "system", 19042, 10*time.Second)
	sess, err := cql.OpenSession(cfg)
	if err != nil {
		t.Fatalf("OpenSession system: %v", err)
	}
	if err := sess.Query(`CREATE KEYSPACE IF NOT EXISTS engagerise_t037c_ad
		WITH replication = {'class': 'SimpleStrategy', 'replication_factor': 1}`).Exec(); err != nil {
		sess.Close()
		t.Fatalf("CREATE KEYSPACE: %v", err)
	}
	if err := sess.Query(`CREATE TABLE IF NOT EXISTS engagerise_t037c_ad.items_t037c (
		pk text,
		sk text,
		created_at timestamp,
		attrs text,
		PRIMARY KEY ((pk), sk)
	)`).Exec(); err != nil {
		sess.Close()
		t.Fatalf("CREATE TABLE: %v", err)
	}
	t.Cleanup(func() {
		if err := sess.Query("DROP KEYSPACE IF EXISTS engagerise_t037c_ad").Exec(); err != nil {
			t.Errorf("DROP KEYSPACE: %v", err)
		}
		sess.Close()
	})
}

func cqlProviderConfig() map[string]interface{} {
	return map[string]interface{}{
		"provider":   "cql",
		"hosts":      "127.0.0.1",
		"port":       float64(19042),
		"keyspace":   "engagerise_t037c_ad",
		"table_name": "items_t037c",
	}
}

func normalize(t *testing.T, item map[string]interface{}) map[string]interface{} {
	t.Helper()
	out := make(map[string]interface{}, len(item))
	for k, v := range item {
		av, err := cql.AVPlain(v)
		if err != nil {
			t.Fatalf("AVPlain(%v): %v", v, err)
		}
		out[k] = av
	}
	return out
}

func assertItemEqual(t *testing.T, want, got map[string]interface{}) {
	t.Helper()
	w, g := normalize(t, want), normalize(t, got)
	if !reflect.DeepEqual(w, g) {
		t.Errorf("itens divergem:\n obtido %v\nesperado %v", g, w)
	}
}

func TestOpenTableCQLDescobertaVenceHint(t *testing.T) {
	setupCQLTestKeyspace(t)
	config := cqlProviderConfig()
	// Hints divergentes: a descoberta vence e o hint e ignorado.
	config["partition_key"] = "hint_errado"
	config["sort_key"] = "hint_errado_sk"
	handle, err := OpenTableFromProviderConfig("items_t037c", config)
	if err != nil {
		t.Fatalf("OpenTableFromProviderConfig: %v", err)
	}
	defer handle.Session.Close()
	if handle.Session == nil || handle.Schema == nil {
		t.Fatal("handle sem sessao/schema CQL")
	}
	if handle.Collection != nil {
		t.Error("Collection deveria ficar nil no provider cql")
	}
	if handle.PartitionKey != "pk" {
		t.Errorf("descoberta deveria vencer o hint: PartitionKey %q", handle.PartitionKey)
	}
	if handle.SortKey != "sk" || handle.ClusteringKey != "sk" {
		t.Errorf("clustering errado: SortKey %q ClusteringKey %q", handle.SortKey, handle.ClusteringKey)
	}
	if handle.Keyspace != "engagerise_t037c_ad" {
		t.Errorf("keyspace errado: %q", handle.Keyspace)
	}
}

func TestOpenTableCQLIdentificadorInvalido(t *testing.T) {
	config := cqlProviderConfig()
	_, err := OpenTableFromProviderConfig("x'; DROP TABLE", config)
	if err == nil || !strings.Contains(err.Error(), "identificador_invalido") {
		t.Errorf("nome malicioso: esperado erro identificador_invalido, obtido %v", err)
	}
}

func TestQueryCQLSemPartitionKeyEstavel(t *testing.T) {
	// Offline: o erro acontece antes de tocar a sessao.
	handle := &TableHandle{
		Schema: &cql.TableSchema{
			Keyspace:     "engagerise_t037c_ad",
			Table:        "items_t037c",
			PartitionKey: cql.ColumnMeta{Name: "pk", Type: "text", Kind: "partition_key"},
			Columns:      map[string]string{"pk": "text", "attrs": "text"},
		},
	}
	// Sem sessao o requireCQL falha primeiro; para isolar o erro estavel da
	// query, monte o caminho direto no cql.PartitionKeyFilter.
	if err := requireCQL(handle); err == nil {
		t.Error("requireCQL deveria falhar sem sessao")
	}
	_, err := cql.PartitionKeyFilter(handle.Schema, []cql.Filter{{Field: "name", Operator: "=", Value: "x"}})
	if err == nil || !strings.Contains(err.Error(), "query_sem_partition_key") {
		t.Errorf("esperado query_sem_partition_key, obtido %v", err)
	}
	// E o adapter classifica preservando o codigo estavel na mensagem.
	classificado := classifyCQLError("QUERY", err)
	if !strings.Contains(classificado.Error(), "query_sem_partition_key") {
		t.Errorf("classificacao perdeu o codigo estavel: %v", classificado)
	}
}

func TestRoundTripCQLAdapterLive(t *testing.T) {
	setupCQLTestKeyspace(t)
	handle, err := OpenTableFromProviderConfig("items_t037c", cqlProviderConfig())
	if err != nil {
		t.Fatalf("OpenTableFromProviderConfig: %v", err)
	}
	defer handle.Session.Close()
	ctx := context.Background()

	// Item com >= 6 atributos cobrindo S/N/BOOL/L/M.
	item := Item{
		"pk":         "user@x.com",
		"sk":         "001",
		"created_at": "2024-01-02T03:04:05+00:00",
		"name":       "Ada",
		"age":        json.Number("37"),
		"score":      json.Number("3.14"),
		"active":     true,
		"tags":       []interface{}{"a", "b"},
		"meta":       map[string]interface{}{"nivel": json.Number("2"), "cor": "azul"},
	}
	keys := Item{"pk": "user@x.com", "sk": "001"}

	// PutItem -> GetItem deep-equal.
	if err := PutItemCQL(ctx, handle, item); err != nil {
		t.Fatalf("PutItemCQL: %v", err)
	}
	got, err := GetItemByKeyCQL(ctx, handle, keys)
	if err != nil {
		t.Fatalf("GetItemByKeyCQL: %v", err)
	}
	assertItemEqual(t, item, got)

	// UpdateItem modifica 1 campo e adiciona outro.
	if err := UpdateItemByKeyCQL(ctx, handle, keys, Item{"age": json.Number("38"), "novo": "campo"}); err != nil {
		t.Fatalf("UpdateItemByKeyCQL: %v", err)
	}
	got, err = GetItemByKeyCQL(ctx, handle, keys)
	if err != nil {
		t.Fatalf("GetItem pos-update: %v", err)
	}
	merged := Item{}
	for k, v := range item {
		merged[k] = v
	}
	merged["age"] = json.Number("38")
	merged["novo"] = "campo"
	assertItemEqual(t, merged, got)

	// Query por partition key devolve o item.
	result, err := QueryCQL(ctx, handle, []QueryFilter{{Field: "pk", Operator: "=", Value: "user@x.com"}})
	if err != nil {
		t.Fatalf("QueryCQL: %v", err)
	}
	if result.Count != 1 {
		t.Fatalf("QueryCQL devolveu %d itens, esperado 1", result.Count)
	}
	assertItemEqual(t, merged, result.Items[0])

	// Query sem partition key: erro estavel query_sem_partition_key.
	_, err = QueryCQL(ctx, handle, []QueryFilter{{Field: "name", Operator: "=", Value: "Ada"}})
	if err == nil || !strings.Contains(err.Error(), "query_sem_partition_key") {
		t.Errorf("query sem pk: esperado query_sem_partition_key, obtido %v", err)
	}

	// Scan com filtro client-side encontra.
	scan, err := ScanCQL(ctx, handle, []QueryFilter{{Field: "name", Operator: "=", Value: "Ada"}})
	if err != nil {
		t.Fatalf("ScanCQL: %v", err)
	}
	if scan.Count != 1 {
		t.Fatalf("ScanCQL com filtro devolveu %d itens, esperado 1", scan.Count)
	}
	// Scan sem filtro tambem encontra.
	scanAll, err := ScanCQL(ctx, handle, nil)
	if err != nil {
		t.Fatalf("ScanCQL sem filtro: %v", err)
	}
	if scanAll.Count != 1 {
		t.Fatalf("ScanCQL sem filtro devolveu %d itens, esperado 1", scanAll.Count)
	}

	// DeleteItem -> GetItem not-found.
	if err := DeleteItemByKeyCQL(ctx, handle, keys); err != nil {
		t.Fatalf("DeleteItemByKeyCQL: %v", err)
	}
	_, err = GetItemByKeyCQL(ctx, handle, keys)
	dberr, ok := err.(*DatabaseError)
	if !ok || dberr.Code != "NOT_FOUND" {
		t.Errorf("GetItem pos-delete: esperado NOT_FOUND, obtido %v", err)
	}
}

func TestDecodeItemPreserveNumbers(t *testing.T) {
	item, err := DecodeItemPreserveNumbers(`{"a": 5, "b": 5.0, "c": "x"}`)
	if err != nil {
		t.Fatalf("DecodeItemPreserveNumbers: %v", err)
	}
	if n, ok := item["a"].(json.Number); !ok || n.String() != "5" {
		t.Errorf("literal 5 perdido: %T %v", item["a"], item["a"])
	}
	if n, ok := item["b"].(json.Number); !ok || n.String() != "5.0" {
		t.Errorf("literal 5.0 perdido: %T %v", item["b"], item["b"])
	}
	av, err := cql.AVPlain(item["a"])
	if err != nil {
		t.Fatalf("AVPlain: %v", err)
	}
	if !reflect.DeepEqual(av, map[string]interface{}{"N": "5"}) {
		t.Errorf("N deveria carregar o literal exato, obtido %v", av)
	}
}
