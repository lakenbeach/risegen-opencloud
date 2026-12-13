package cql

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/gocql/gocql"
)

// ---------------------------------------------------------------------------
// Offline: construcao de query/encode/coercao — sem Cassandra.
// ---------------------------------------------------------------------------

func testSchema() *TableSchema {
	return &TableSchema{
		Keyspace:      "engagerise_t037c",
		Table:         "items_t037c",
		PartitionKey:  ColumnMeta{Name: "pk", Type: "text", Kind: "partition_key"},
		ClusteringKey: ColumnMeta{Name: "sk", Type: "text", Kind: "clustering"},
		HasClustering: true,
		Columns: map[string]string{
			"pk":         "text",
			"sk":         "text",
			"created_at": "timestamp",
			"attrs":      "text",
		},
	}
}

func TestValidarIdentificador(t *testing.T) {
	for _, ok := range []string{"engagerise_users", "a", "x9_y"} {
		if err := ValidarIdentificador(ok); err != nil {
			t.Errorf("ValidarIdentificador(%q): erro inesperado %v", ok, err)
		}
	}
	for _, bad := range []string{"x'; DROP TABLE", "1abc", "ABC", "a b", "", "a.b"} {
		err := ValidarIdentificador(bad)
		if !errors.Is(err, ErrIdentificadorInvalido) {
			t.Errorf("ValidarIdentificador(%q): esperado ErrIdentificadorInvalido, obtido %v", bad, err)
			continue
		}
		if !strings.Contains(err.Error(), "identificador_invalido") {
			t.Errorf("ValidarIdentificador(%q): mensagem sem codigo estavel: %v", bad, err)
		}
	}
}

func TestEncodeRowParticionaBlobVsTipadas(t *testing.T) {
	schema := testSchema()
	item := map[string]interface{}{
		"pk":         "user@x.com",
		"sk":         "001",
		"created_at": "2024-01-02T03:04:05+00:00",
		"name":       "Ada",
		"age":        37,
		"active":     true,
	}
	row, err := EncodeRow(item, schema)
	if err != nil {
		t.Fatalf("EncodeRow: %v", err)
	}
	if row["pk"] != "user@x.com" || row["sk"] != "001" {
		t.Errorf("chaves nativas erradas: %v %v", row["pk"], row["sk"])
	}
	if _, ok := row["created_at"].(time.Time); !ok {
		t.Errorf("created_at deveria coagir a time.Time, obtido %T", row["created_at"])
	}
	blob, ok := row["attrs"].(string)
	if !ok {
		t.Fatalf("attrs ausente ou nao-string: %T", row["attrs"])
	}
	// O blob NAO carrega colunas tipadas — apenas o resto.
	if strings.Contains(blob, "created_at") || strings.Contains(blob, "pk") {
		t.Errorf("blob nao deveria carregar colunas tipadas: %s", blob)
	}
	want := `{"active":{"BOOL":true},"age":{"N":"37"},"name":{"S":"Ada"}}`
	if blob != want {
		t.Errorf("blob byte-exato:\n obtido %s\nesperado %s", blob, want)
	}
}

func TestEncodeRowTipadaAusenteViraNil(t *testing.T) {
	schema := testSchema()
	row, err := EncodeRow(map[string]interface{}{"pk": "a", "sk": "b"}, schema)
	if err != nil {
		t.Fatalf("EncodeRow: %v", err)
	}
	if v, present := row["created_at"]; !present || v != nil {
		t.Errorf("coluna tipada ausente deveria vir nil presente na row, obtido %v (present=%v)", v, present)
	}
	if row["attrs"] != "{}" {
		t.Errorf("attrs deveria ser '{}' com resto vazio, obtido %v", row["attrs"])
	}
}

func TestAVPlainNumeroLiteral(t *testing.T) {
	av, err := AVPlain(json.Number("5"))
	if err != nil {
		t.Fatalf("AVPlain: %v", err)
	}
	if !reflect.DeepEqual(av, map[string]interface{}{"N": "5"}) {
		t.Errorf("json.Number 5: obtido %v", av)
	}
	av, _ = AVPlain(json.Number("5.0"))
	if !reflect.DeepEqual(av, map[string]interface{}{"N": "5.0"}) {
		t.Errorf("json.Number 5.0: obtido %v", av)
	}
	av, _ = AVPlain(5)
	if !reflect.DeepEqual(av, map[string]interface{}{"N": "5"}) {
		t.Errorf("int 5: obtido %v", av)
	}
	av, _ = AVPlain(3.14)
	if !reflect.DeepEqual(av, map[string]interface{}{"N": "3.14"}) {
		t.Errorf("float 3.14: obtido %v", av)
	}
}

func TestPlainDeAVNumero(t *testing.T) {
	v, err := PlainDeAV(map[string]interface{}{"N": "42"})
	if err != nil {
		t.Fatalf("PlainDeAV: %v", err)
	}
	if v != int64(42) {
		t.Errorf("N integral deveria virar int64, obtido %T %v", v, v)
	}
	v, _ = PlainDeAV(map[string]interface{}{"N": "3.14"})
	if v != float64(3.14) {
		t.Errorf("N fracionario deveria virar float64, obtido %T %v", v, v)
	}
}

func TestDatetimeDe(t *testing.T) {
	// ISO com timezone.
	v, err := datetimeDe(map[string]interface{}{"S": "2024-01-02T03:04:05+00:00"})
	if err != nil {
		t.Fatalf("datetimeDe ISO: %v", err)
	}
	ts := v.(time.Time)
	if ts.UTC().Format("2006-01-02T15:04:05") != "2024-01-02T03:04:05" {
		t.Errorf("ISO parse errado: %v", ts)
	}
	// Epoch em segundos.
	v, err = datetimeDe(map[string]interface{}{"N": "1704164645"})
	if err != nil {
		t.Fatalf("datetimeDe epoch: %v", err)
	}
	if v.(time.Time).Unix() != 1704164645 {
		t.Errorf("epoch s errado: %v", v)
	}
	// Epoch em milissegundos.
	v, _ = datetimeDe(map[string]interface{}{"N": "1704164645000"})
	if v.(time.Time).Unix() != 1704164645 {
		t.Errorf("epoch ms errado: %v", v)
	}
	// String vazia apaga a celula.
	v, _ = datetimeDe(map[string]interface{}{"S": ""})
	if v != nil {
		t.Errorf("string vazia deveria virar nil, obtido %v", v)
	}
}

func TestPlainColTimestamp(t *testing.T) {
	ts := time.Date(2024, 1, 2, 3, 4, 5, 0, time.UTC)
	v, err := PlainCol("created_at", "timestamp", ts)
	if err != nil {
		t.Fatalf("PlainCol: %v", err)
	}
	if v != "2024-01-02T03:04:05+00:00" {
		t.Errorf("ISO de volta errado: %v", v)
	}
	// expires_at volta epoch inteiro — excecao medida da fachada.
	v, _ = PlainCol("expires_at", "timestamp", ts)
	if v != int64(1704164645) {
		t.Errorf("expires_at deveria voltar epoch, obtido %T %v", v, v)
	}
	// Microssegundo nao-zero: 6 digitos como o isoformat do Python.
	tsMicro := time.Date(2024, 1, 2, 3, 4, 5, 123000000, time.UTC)
	v, _ = PlainCol("created_at", "timestamp", tsMicro)
	if v != "2024-01-02T03:04:05.123000+00:00" {
		t.Errorf("ISO com micros errado: %v", v)
	}
}

func TestPartitionKeyFilterEstavel(t *testing.T) {
	schema := testSchema()
	_, err := PartitionKeyFilter(schema, []Filter{{Field: "sk", Operator: "=", Value: "x"}})
	if !errors.Is(err, ErrSemPartitionKey) {
		t.Fatalf("esperado ErrSemPartitionKey, obtido %v", err)
	}
	if !strings.Contains(err.Error(), "query_sem_partition_key") {
		t.Errorf("mensagem sem codigo estavel: %v", err)
	}
	v, err := PartitionKeyFilter(schema, []Filter{{Field: "pk", Operator: "=", Value: "user@x.com"}})
	if err != nil {
		t.Fatalf("PartitionKeyFilter: %v", err)
	}
	if v != "user@x.com" {
		t.Errorf("bind da pk errado: %v", v)
	}
}

func TestDecodeRowRoundTripOffline(t *testing.T) {
	schema := testSchema()
	item := map[string]interface{}{
		"pk":         "user@x.com",
		"sk":         "001",
		"created_at": "2024-01-02T03:04:05+00:00",
		"name":       "Ada",
		"tags":       []interface{}{"a", "b"},
		"meta":       map[string]interface{}{"x": 1},
	}
	row, err := EncodeRow(item, schema)
	if err != nil {
		t.Fatalf("EncodeRow: %v", err)
	}
	back, err := DecodeRow(row, schema)
	if err != nil {
		t.Fatalf("DecodeRow: %v", err)
	}
	assertSemanticallyEqual(t, item, back)
}

// assertSemanticallyEqual compara dois itens plain pela forma AttributeValue
// canonica — numeros comparam como strings N, sem ruido de tipo Go.
func assertSemanticallyEqual(t *testing.T, want, got map[string]interface{}) {
	t.Helper()
	norm := func(item map[string]interface{}) map[string]interface{} {
		out := make(map[string]interface{}, len(item))
		for k, v := range item {
			av, err := AVPlain(v)
			if err != nil {
				t.Fatalf("AVPlain(%v): %v", v, err)
			}
			out[k] = av
		}
		return out
	}
	w, g := norm(want), norm(got)
	if !reflect.DeepEqual(w, g) {
		t.Errorf("itens divergem:\n obtido %v\nesperado %v", g, w)
	}
}

// ---------------------------------------------------------------------------
// Live: round-trip de ponta a ponta contra 127.0.0.1:19042 (aceite A3).
// Keyspace de teste engagerise_t037c criado e dropado pelo proprio teste —
// nunca se escreve nas tabelas do keyspace engagerise.
// ---------------------------------------------------------------------------

func liveSession(t *testing.T, keyspace string) *gocql.Session {
	t.Helper()
	cfg := NewClusterConfig([]string{"127.0.0.1"}, keyspace, 19042, 10*time.Second)
	sess, err := OpenSession(cfg)
	if err != nil {
		t.Fatalf("OpenSession: %v", err)
	}
	return sess
}

func setupTestKeyspace(t *testing.T) *gocql.Session {
	t.Helper()
	cfg := NewClusterConfig([]string{"127.0.0.1"}, "system", 19042, 10*time.Second)
	sess, err := OpenSession(cfg)
	if err != nil {
		t.Fatalf("OpenSession system: %v", err)
	}
	if err := sess.Query(`CREATE KEYSPACE IF NOT EXISTS engagerise_t037c
		WITH replication = {'class': 'SimpleStrategy', 'replication_factor': 1}`).Exec(); err != nil {
		sess.Close()
		t.Fatalf("CREATE KEYSPACE: %v", err)
	}
	if err := sess.Query(`CREATE TABLE IF NOT EXISTS engagerise_t037c.items_t037c (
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
		if err := sess.Query("DROP KEYSPACE IF EXISTS engagerise_t037c").Exec(); err != nil {
			t.Errorf("DROP KEYSPACE: %v", err)
		}
		sess.Close()
	})
	return sess
}

func discoverTestSchema(t *testing.T, sess *gocql.Session) *TableSchema {
	t.Helper()
	// A descoberta le system_schema no keyspace da sessao.
	schema, err := DiscoverSchema(sess, "engagerise_t037c", "items_t037c")
	if err != nil {
		t.Fatalf("DiscoverSchema: %v", err)
	}
	if schema.PartitionKey.Name != "pk" || !schema.HasClustering || schema.ClusteringKey.Name != "sk" {
		t.Fatalf("schema descoberto errado: %+v", schema)
	}
	return schema
}

func TestRoundTripLive(t *testing.T) {
	setupTestKeyspace(t)
	sess := liveSession(t, "engagerise_t037c")
	defer sess.Close()
	schema := discoverTestSchema(t, sess)
	ctx := context.Background()

	item := map[string]interface{}{
		"pk":         "user@x.com",
		"sk":         "001",
		"created_at": "2024-01-02T03:04:05+00:00",
		"name":       "Ada",
		"age":        37,
		"score":      3.14,
		"active":     true,
		"tags":       []interface{}{"a", "b"},
		"meta":       map[string]interface{}{"nivel": 2, "cor": "azul"},
	}
	keys := map[string]interface{}{"pk": "user@x.com", "sk": "001"}

	// PutItem -> GetItem deep-equal.
	if err := PutItemCQL(ctx, sess, schema, item); err != nil {
		t.Fatalf("PutItemCQL: %v", err)
	}
	got, err := GetItemCQL(ctx, sess, schema, keys)
	if err != nil {
		t.Fatalf("GetItemCQL: %v", err)
	}
	assertSemanticallyEqual(t, item, got)

	// UpdateItem modifica 1 campo e adiciona outro; demais preservados.
	updates := map[string]interface{}{"age": 38, "novo": "campo"}
	if err := UpdateItemCQL(ctx, sess, schema, keys, updates); err != nil {
		t.Fatalf("UpdateItemCQL: %v", err)
	}
	got, err = GetItemCQL(ctx, sess, schema, keys)
	if err != nil {
		t.Fatalf("GetItemCQL pos-update: %v", err)
	}
	merged := map[string]interface{}{}
	for k, v := range item {
		merged[k] = v
	}
	merged["age"] = 38
	merged["novo"] = "campo"
	assertSemanticallyEqual(t, merged, got)

	// Query por partition key devolve o item.
	rows, err := SelectRows(ctx, sess, schema, []Filter{{Field: "pk", Operator: "=", Value: "user@x.com"}})
	if err != nil {
		t.Fatalf("SelectRows query: %v", err)
	}
	if len(rows) != 1 {
		t.Fatalf("query devolveu %d itens, esperado 1", len(rows))
	}
	assertSemanticallyEqual(t, merged, rows[0])

	// Query sem partition key: erro estavel.
	if _, err := PartitionKeyFilter(schema, []Filter{{Field: "name", Operator: "=", Value: "Ada"}}); !errors.Is(err, ErrSemPartitionKey) {
		t.Errorf("query sem partition key: esperado ErrSemPartitionKey, obtido %v", err)
	}

	// Scan sem restricao encontra o item.
	all, err := SelectRows(ctx, sess, schema, nil)
	if err != nil {
		t.Fatalf("SelectRows scan: %v", err)
	}
	if len(all) != 1 {
		t.Fatalf("scan devolveu %d itens, esperado 1", len(all))
	}

	// DeleteItem -> GetItem not-found.
	if err := DeleteItemCQL(ctx, sess, schema, keys); err != nil {
		t.Fatalf("DeleteItemCQL: %v", err)
	}
	if _, err := GetItemCQL(ctx, sess, schema, keys); !errors.Is(err, ErrNaoEncontrado) {
		t.Errorf("GetItem pos-delete: esperado ErrNaoEncontrado, obtido %v", err)
	}
}

func TestDiscoverSchemaLiveEngageriseUsers(t *testing.T) {
	requireEngageriseContractSchema(t)
	// Leitura-only no keyspace de contrato: engagerise_users tem particao
	// email e nenhum clustering, conforme o DDL congelado.
	sess := liveSession(t, "engagerise")
	defer sess.Close()
	schema, err := DiscoverSchema(sess, "engagerise", "engagerise_users")
	if err != nil {
		t.Fatalf("DiscoverSchema engagerise_users: %v", err)
	}
	if schema.PartitionKey.Name != "email" {
		t.Errorf("partition key: obtido %q, esperado email", schema.PartitionKey.Name)
	}
	if schema.HasClustering {
		t.Errorf("engagerise_users nao tem clustering, obtido %q", schema.ClusteringKey.Name)
	}
	for col, want := range map[string]string{"email": "text", "created_at": "timestamp", "updated_at": "timestamp", "attrs": "text"} {
		if schema.Columns[col] != want {
			t.Errorf("coluna %s: obtido %q, esperado %q", col, schema.Columns[col], want)
		}
	}
}

func TestDiscoverSchemaFalhaAlta(t *testing.T) {
	setupTestKeyspace(t)
	sys := liveSession(t, "system")
	defer sys.Close()
	// Tabela multi-clustering no keyspace de teste: descoberta deve falhar alto.
	if err := sys.Query(`CREATE TABLE IF NOT EXISTS engagerise_t037c.multi_ck (
		pk text, c1 text, c2 text, attrs text, PRIMARY KEY ((pk), c1, c2)
	)`).Exec(); err != nil {
		t.Fatalf("CREATE TABLE multi_ck: %v", err)
	}
	sess := liveSession(t, "engagerise_t037c")
	defer sess.Close()
	if _, err := DiscoverSchema(sess, "engagerise_t037c", "multi_ck"); !errors.Is(err, ErrChaveComposta) {
		t.Errorf("multi-clustering: esperado ErrChaveComposta, obtido %v", err)
	}
	if _, err := DiscoverSchema(sess, "engagerise_t037c", "inexistente"); !errors.Is(err, ErrTabelaNaoEncontrada) {
		t.Errorf("tabela inexistente: esperado ErrTabelaNaoEncontrada, obtido %v", err)
	}
	if _, err := DiscoverSchema(sess, "engagerise_t037c", "x'; DROP TABLE"); !errors.Is(err, ErrIdentificadorInvalido) {
		t.Errorf("nome malicioso: esperado ErrIdentificadorInvalido, obtido %v", err)
	}
}
