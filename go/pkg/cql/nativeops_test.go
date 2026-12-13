package cql

// Aceites A3 e A5 da T038b: round-trip nativo vivo contra 127.0.0.1:19042 e
// interop com a fachada Python de producao. O keyspace engagerise_t038b e
// exclusivo deste pacote/fatia, criado e dropado pelo proprio teste; a tabela
// usa o nome engagerise_campaign_posts porque o tradutor T038a consome o DDL
// congelado por nome de tabela.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/gocql/gocql"
)

const nativeTestKeyspace = "engagerise_t038b"

func setupNativeTestKeyspace(t *testing.T) {
	t.Helper()
	cfg := NewClusterConfig([]string{"127.0.0.1"}, "system", 19042, 10*time.Second)
	sess, err := OpenSession(cfg)
	if err != nil {
		t.Fatalf("OpenSession system: %v", err)
	}
	if err := sess.Query(fmt.Sprintf(`CREATE KEYSPACE IF NOT EXISTS %s
		WITH replication = {'class': 'SimpleStrategy', 'replication_factor': 1}`, nativeTestKeyspace)).Exec(); err != nil {
		sess.Close()
		t.Fatalf("CREATE KEYSPACE: %v", err)
	}
	if err := sess.Query(fmt.Sprintf(`CREATE TABLE IF NOT EXISTS %s.engagerise_campaign_posts (
		campaign_id text,
		post_id text,
		published_at timestamp,
		attrs text,
		PRIMARY KEY ((campaign_id), post_id)
	)`, nativeTestKeyspace)).Exec(); err != nil {
		sess.Close()
		t.Fatalf("CREATE TABLE campaign_posts: %v", err)
	}
	if err := sess.Query(fmt.Sprintf(`CREATE TABLE IF NOT EXISTS %s.engagerise_counters (
		counter_scope text,
		counter_name text,
		value counter,
		PRIMARY KEY ((counter_scope), counter_name)
	)`, nativeTestKeyspace)).Exec(); err != nil {
		sess.Close()
		t.Fatalf("CREATE TABLE counters: %v", err)
	}
	t.Cleanup(func() {
		if err := sess.Query("DROP KEYSPACE IF EXISTS " + nativeTestKeyspace).Exec(); err != nil {
			t.Errorf("DROP KEYSPACE: %v", err)
		}
		sess.Close()
	})
}

func liveNativeSession(t *testing.T) *gocql.Session {
	t.Helper()
	cfg := NewClusterConfig([]string{"127.0.0.1"}, nativeTestKeyspace, 19042, 10*time.Second)
	sess, err := OpenSession(cfg)
	if err != nil {
		t.Fatalf("OpenSession %s: %v", nativeTestKeyspace, err)
	}
	return sess
}

func discoverNativeSchema(t *testing.T, sess *gocql.Session) *TableSchema {
	t.Helper()
	schema, err := DiscoverSchema(sess, nativeTestKeyspace, "engagerise_campaign_posts")
	if err != nil {
		t.Fatalf("DiscoverSchema: %v", err)
	}
	return schema
}

func campaignPost(pk, sk string, extras map[string]interface{}) map[string]interface{} {
	item := map[string]interface{}{"campaign_id": pk, "post_id": sk}
	for k, v := range extras {
		item[k] = v
	}
	return item
}

func TestNativeOpsLiveRoundTrip(t *testing.T) {
	setupNativeTestKeyspace(t)
	sess := liveNativeSession(t)
	defer sess.Close()
	schema := discoverNativeSchema(t, sess)
	ctx := context.Background()

	// PutItem simples.
	item := campaignPost("camp-live", "post000", map[string]interface{}{
		"title": "old", "obsolete": "x", "score": json.Number("1"), "kind": "odd",
	})
	if err := NativePutItem(ctx, sess, schema, item, "", nil, nil); err != nil {
		t.Fatalf("NativePutItem simples: %v", err)
	}

	// PutItem conditional attribute_not_exists(pk): sucesso e depois falha
	// com o code estavel do ClientError Python.
	condItem := campaignPost("camp-live", "post-cond", map[string]interface{}{"title": "cond"})
	cond := "attribute_not_exists(campaign_id)"
	if err := NativePutItem(ctx, sess, schema, condItem, cond, nil, nil); err != nil {
		t.Fatalf("NativePutItem condicional inicial: %v", err)
	}
	err := NativePutItem(ctx, sess, schema, condItem, cond, nil, nil)
	if err == nil {
		t.Fatal("segunda put condicional deveria falhar")
	}
	var clientErr *ClientError
	if !errors.As(err, &clientErr) || clientErr.Code != "ConditionalCheckFailedException" {
		t.Fatalf("code condicional errado: %#v (err=%v)", clientErr, err)
	}

	// UpdateItem SET + REMOVE + ADD numerico em attrs, com ReturnValues.
	attrs, err := NativeUpdateItem(ctx, sess, schema,
		map[string]interface{}{"campaign_id": "camp-live", "post_id": "post000"},
		"SET title = :title REMOVE obsolete ADD score :inc",
		"", nil,
		map[string]interface{}{":title": "new", ":inc": json.Number("2")},
		"UPDATED_NEW",
	)
	if err != nil {
		t.Fatalf("NativeUpdateItem: %v", err)
	}
	wantUpdated := map[string]interface{}{"title": "new", "score": int64(3)}
	if !reflect.DeepEqual(attrs, wantUpdated) {
		t.Fatalf("UPDATED_NEW diverge:\n obtido %#v\nesperado %#v", attrs, wantUpdated)
	}

	// Condicao sobre nome residente no blob attrs: avaliacao local + CAS do
	// blob inteiro, como na fachada. A primeira substituicao ve version=1;
	// a segunda repete a mesma condicao e falha porque a versao mudou.
	attrsItem := campaignPost("camp-live", "post-attrs", map[string]interface{}{
		"version": json.Number("1"), "title": "attrs",
	})
	if err := NativePutItem(ctx, sess, schema, attrsItem, "", nil, nil); err != nil {
		t.Fatalf("put attrs base: %v", err)
	}
	attrsItem["version"] = json.Number("2")
	if err := NativePutItem(ctx, sess, schema, attrsItem,
		"version = :old", nil, map[string]interface{}{":old": json.Number("1")}); err != nil {
		t.Fatalf("put com condicao attrs: %v", err)
	}
	err = NativePutItem(ctx, sess, schema, attrsItem,
		"version = :old", nil, map[string]interface{}{":old": json.Number("1")})
	if err == nil {
		t.Fatal("put attrs repetida deveria falhar no CAS/condicao")
	}
	if !errors.As(err, &clientErr) || clientErr.Code != "ConditionalCheckFailedException" {
		t.Fatalf("code condicional attrs errado: %#v (err=%v)", clientErr, err)
	}

	// Update com condicao attrs positiva/negativa e incremento SET n = n + :x.
	if _, err := NativeUpdateItem(ctx, sess, schema,
		map[string]interface{}{"campaign_id": "camp-live", "post_id": "post-attrs"},
		"SET version = version + :inc", "attribute_exists(title)", nil,
		map[string]interface{}{":inc": json.Number("3")}, "UPDATED_NEW"); err != nil {
		t.Fatalf("update condicional attrs/incremento: %v", err)
	}
	_, err = NativeUpdateItem(ctx, sess, schema,
		map[string]interface{}{"campaign_id": "camp-live", "post_id": "post-attrs"},
		"SET title = :title", "attribute_not_exists(title)", nil,
		map[string]interface{}{":title": "no"}, "NONE")
	if err == nil {
		t.Fatal("update com condicao attrs falsa deveria falhar")
	}
	if !errors.As(err, &clientErr) || clientErr.Code != "ConditionalCheckFailedException" {
		t.Fatalf("code update condicional attrs errado: %#v (err=%v)", clientErr, err)
	}

	// DeleteItem ALL_OLD devolve o item previo completo (sem obsolete).
	old, err := NativeDeleteItem(ctx, sess, schema,
		map[string]interface{}{"campaign_id": "camp-live", "post_id": "post000"},
		"", nil, nil, "ALL_OLD")
	if err != nil {
		t.Fatalf("NativeDeleteItem ALL_OLD: %v", err)
	}
	if old["title"] != "new" || old["score"] != int64(3) {
		t.Fatalf("ALL_OLD diverge: %#v", old)
	}
	if _, present := old["obsolete"]; present {
		t.Fatalf("ALL_OLD vazou atributo removido: %#v", old)
	}

	// Cinco itens para paginacao begins_with. kind alterna odd/even para o
	// FilterExpression reduzir Count sem reduzir ScannedCount.
	for i := 1; i <= 5; i++ {
		kind := "odd"
		if i%2 == 0 {
			kind = "even"
		}
		it := campaignPost("camp-query", fmt.Sprintf("post%03d", i), map[string]interface{}{
			"seq": json.Number(fmt.Sprint(i)), "kind": kind,
		})
		if err := NativePutItem(ctx, sess, schema, it, "", nil, nil); err != nil {
			t.Fatalf("put query %d: %v", i, err)
		}
	}

	// Paginas de tamanho 2: ordem e conteudo exatos; LEK contem somente as
	// chaves tipadas plain (campaign_id/post_id), nunca attrs.
	values := map[string]interface{}{":skval": "post"}
	gotSKs := []string{}
	var start map[string]interface{}
	for page := 0; page < 4; page++ {
		res, err := NativeQuery(ctx, sess, schema,
			"campaign_id", "camp-query", "post_id", "begins_with", "", "",
			nil, values, 2, start, true, true)
		if err != nil {
			t.Fatalf("query pagina %d: %v", page, err)
		}
		for _, item := range res.Items {
			gotSKs = append(gotSKs, item["post_id"].(string))
		}
		if len(start) == 0 && page == 0 {
			if res.LastEvaluatedKey == nil || len(res.LastEvaluatedKey) != 2 {
				t.Fatalf("LEK da primeira pagina errado/ausente: %#v", res.LastEvaluatedKey)
			}
			if _, vazou := res.LastEvaluatedKey["kind"]; vazou {
				t.Fatalf("LEK vazou attr: %#v", res.LastEvaluatedKey)
			}
		}
		if res.LastEvaluatedKey == nil {
			break
		}
		start = res.LastEvaluatedKey
	}
	wantSKs := []string{"post001", "post002", "post003", "post004", "post005"}
	if !reflect.DeepEqual(gotSKs, wantSKs) {
		t.Fatalf("paginacao diverge: obtido %v esperado %v", gotSKs, wantSKs)
	}

	// ScanIndexForward=false: ORDER BY clustering DESC.
	desc, err := NativeQuery(ctx, sess, schema,
		"campaign_id", "camp-query", "post_id", "begins_with", "", "",
		nil, values, 0, nil, false, false)
	if err != nil {
		t.Fatalf("query desc: %v", err)
	}
	gotDesc := []string{}
	for _, item := range desc.Items {
		gotDesc = append(gotDesc, item["post_id"].(string))
	}
	wantDesc := []string{"post005", "post004", "post003", "post002", "post001"}
	if !reflect.DeepEqual(gotDesc, wantDesc) {
		t.Fatalf("ordem desc diverge: obtido %v esperado %v", gotDesc, wantDesc)
	}

	// FilterExpression client-side: Count pos-filtro, ScannedCount pre-filtro.
	filterValues := map[string]interface{}{":skval": "post", ":kind": "even"}
	filtered, err := NativeQuery(ctx, sess, schema,
		"campaign_id", "camp-query", "post_id", "begins_with", "", "kind = :kind",
		nil, filterValues, 0, nil, true, false)
	if err != nil {
		t.Fatalf("query filtrada: %v", err)
	}
	if filtered.Count != 2 || filtered.ScannedCount != 5 {
		t.Fatalf("Count/ScannedCount divergem: count=%d scanned=%d", filtered.Count, filtered.ScannedCount)
	}
	for _, item := range filtered.Items {
		if item["kind"] != "even" {
			t.Fatalf("filtro devolveu item errado: %#v", item)
		}
	}
}

const pythonFacadeInteropScript = `
import json, sys
sys.path.insert(0, "/home/marcus/Developer/engagerise/engageriseapp/.worktrees/fiscald-deploy")
from cassandra.cluster import Cluster
from backend.db.cql_table import CqlTable

cluster = Cluster(["127.0.0.1"], port=19042)
sess = cluster.connect("engagerise_t038b")
table = CqlTable(sess, "engagerise_t038b", "engagerise_campaign_posts")

# Direcao 1: item escrito pelo NativePutItem-CQL e lido pela fachada Python.
resp = table.get_item(Key={"campaign_id": "camp-interop", "post_id": "go-native"})
item = resp.get("Item")
assert item, "fachada Python nao leu item escrito pelo Go"
assert item["title"] == "from-go", item
assert item["score"] == 7, item
assert "published_at" in item and item["published_at"].startswith("2024-01-02T03:04:05"), item

# Direcao 2: a fachada Python escreve; o teste Go le pelo path nativo.
table.put_item(Item={
    "campaign_id": "camp-interop",
    "post_id": "py-facade",
    "published_at": "2024-02-03T04:05:06+00:00",
    "title": "from-python",
    "score": 11,
})
cluster.shutdown()
print("PY_FACADE_INTEROP_OK")
`

func TestNativePutSubstituiItemInteiroLive(t *testing.T) {
	setupNativeTestKeyspace(t)
	sess := liveNativeSession(t)
	defer sess.Close()
	schema := discoverNativeSchema(t, sess)
	ctx := context.Background()
	cheio := campaignPost("camp-replace", "post001", map[string]interface{}{
		"published_at": "2024-01-02T03:04:05+00:00", "title": "full", "extra": "x",
	})
	if err := NativePutItem(ctx, sess, schema, cheio, "", nil, nil); err != nil {
		t.Fatalf("put cheio: %v", err)
	}
	minimo := campaignPost("camp-replace", "post001", map[string]interface{}{"title": "replacement"})
	if err := NativePutItem(ctx, sess, schema, minimo, "", nil, nil); err != nil {
		t.Fatalf("put replacement: %v", err)
	}
	res, err := NativeQuery(ctx, sess, schema,
		"campaign_id", "camp-replace", "post_id", "=", "", "",
		nil, map[string]interface{}{":skval": "post001"}, 0, nil, true, false)
	if err != nil {
		t.Fatalf("query replacement: %v", err)
	}
	if len(res.Items) != 1 {
		t.Fatalf("esperado 1 item replacement, obtido %d", len(res.Items))
	}
	got := res.Items[0]
	if _, present := got["published_at"]; present {
		t.Fatalf("put nao apagou coluna tipada ausente: %#v", got)
	}
	if _, present := got["extra"]; present {
		t.Fatalf("put nao substituiu blob attrs inteiro: %#v", got)
	}
	if got["title"] != "replacement" {
		t.Fatalf("replacement diverge: %#v", got)
	}
}

func TestNativeUpdateIfNotExistsLive(t *testing.T) {
	setupNativeTestKeyspace(t)
	sess := liveNativeSession(t)
	defer sess.Close()
	schema := discoverNativeSchema(t, sess)
	ctx := context.Background()
	key := map[string]interface{}{"campaign_id": "camp-ine", "post_id": "post001"}
	attrs, err := NativeUpdateItem(ctx, sess, schema, key,
		"SET lease_owner = if_not_exists(lease_owner, :owner)", "", nil,
		map[string]interface{}{":owner": "first"}, "ALL_NEW")
	if err != nil {
		t.Fatalf("if_not_exists em item ausente: %v", err)
	}
	if attrs["lease_owner"] != "first" {
		t.Fatalf("ALL_NEW if_not_exists diverge: %#v", attrs)
	}
	attrs, err = NativeUpdateItem(ctx, sess, schema, key,
		"SET lease_owner = if_not_exists(lease_owner, :owner)", "", nil,
		map[string]interface{}{":owner": "second"}, "ALL_NEW")
	if err != nil {
		t.Fatalf("if_not_exists em item presente: %v", err)
	}
	if attrs["lease_owner"] != "first" {
		t.Fatalf("if_not_exists sobrescreveu valor: %#v", attrs)
	}
}

func TestNativeTypedConditionsLive(t *testing.T) {
	setupNativeTestKeyspace(t)
	sess := liveNativeSession(t)
	defer sess.Close()
	schema := discoverNativeSchema(t, sess)
	ctx := context.Background()
	key := map[string]interface{}{"campaign_id": "camp-typed", "post_id": "post001"}
	item := campaignPost("camp-typed", "post001", map[string]interface{}{
		"published_at": "2024-01-02T03:04:05+00:00", "title": "typed",
	})
	if err := NativePutItem(ctx, sess, schema, item, "", nil, nil); err != nil {
		t.Fatalf("put typed base: %v", err)
	}
	if err := NativePutItem(ctx, sess, schema, item,
		"attribute_exists(published_at)", nil, nil); err != nil {
		t.Fatalf("put IF coluna existe: %v", err)
	}
	err := NativePutItem(ctx, sess, schema, item,
		"attribute_not_exists(published_at)", nil, nil)
	if err == nil {
		t.Fatal("put attribute_not_exists tipada presente deveria falhar")
	}
	var clientErr *ClientError
	if !errors.As(err, &clientErr) || clientErr.Code != "ConditionalCheckFailedException" {
		t.Fatalf("code typed condition diverge: %#v err=%v", clientErr, err)
	}
	if err := NativePutItem(ctx, sess, schema, item,
		"published_at = :ts", nil, map[string]interface{}{":ts": "2024-01-02T03:04:05+00:00"}); err != nil {
		t.Fatalf("put IF igualdade tipada: %v", err)
	}
	old, err := NativeDeleteItem(ctx, sess, schema, key,
		"published_at = :ts", nil, map[string]interface{}{":ts": "2024-01-02T03:04:05+00:00"}, "ALL_OLD")
	if err != nil {
		t.Fatalf("delete IF igualdade tipada: %v", err)
	}
	if old["title"] != "typed" {
		t.Fatalf("delete ALL_OLD tipado diverge: %#v", old)
	}
}

func TestNativeCounterTableLive(t *testing.T) {
	setupNativeTestKeyspace(t)
	sess := liveNativeSession(t)
	defer sess.Close()
	schema, err := DiscoverSchema(sess, nativeTestKeyspace, "engagerise_counters")
	if err != nil {
		t.Fatalf("DiscoverSchema counters: %v", err)
	}
	ctx := context.Background()
	key := map[string]interface{}{"counter_scope": "scope-t038b", "counter_name": "counter-1"}
	attrs, err := NativeUpdateItem(ctx, sess, schema, key,
		"ADD value :n", "", nil, map[string]interface{}{":n": json.Number("5")}, "UPDATED_NEW")
	if err != nil {
		t.Fatalf("ADD counter inicial: %v", err)
	}
	if attrs["value"] != int64(5) {
		t.Fatalf("UPDATED_NEW counter diverge: %#v", attrs)
	}
	attrs, err = NativeUpdateItem(ctx, sess, schema, key,
		"ADD value :n", "", nil, map[string]interface{}{":n": json.Number("2")}, "ALL_OLD")
	if err != nil {
		t.Fatalf("ADD counter segundo: %v", err)
	}
	if attrs["value"] != int64(5) {
		t.Fatalf("ALL_OLD counter diverge: %#v", attrs)
	}
	attrs, err = NativeUpdateItem(ctx, sess, schema, key,
		"ADD value :n", "", nil, map[string]interface{}{":n": json.Number("1")}, "ALL_NEW")
	if err != nil {
		t.Fatalf("ADD counter terceiro: %v", err)
	}
	if attrs["value"] != int64(8) || attrs["counter_scope"] != "scope-t038b" {
		t.Fatalf("ALL_NEW counter diverge: %#v", attrs)
	}
	_, err = NativeUpdateItem(ctx, sess, schema, key,
		"ADD value :n", "attribute_exists(value)", nil, map[string]interface{}{":n": json.Number("1")}, "NONE")
	if err == nil {
		t.Fatal("LWT em counter deveria ser recusado")
	}
	var clientErr *ClientError
	if !errors.As(err, &clientErr) || clientErr.Code != "ValidationException" {
		t.Fatalf("erro LWT counter diverge: %#v err=%v", clientErr, err)
	}
}

func TestNativeInteropPythonFacade(t *testing.T) {
	setupNativeTestKeyspace(t)
	sess := liveNativeSession(t)
	defer sess.Close()
	schema := discoverNativeSchema(t, sess)
	ctx := context.Background()

	item := campaignPost("camp-interop", "go-native", map[string]interface{}{
		"published_at": "2024-01-02T03:04:05+00:00",
		"title":        "from-go",
		"score":        json.Number("7"),
	})
	if err := NativePutItem(ctx, sess, schema, item, "", nil, nil); err != nil {
		t.Fatalf("NativePutItem interop: %v", err)
	}

	if _, err := os.Stat(pythonBin); err != nil {
		t.Fatalf("python do venv ausente: %v", err)
	}
	// runPython e a helper compartilhada da T037c (mesmo venv e mesmo modo de
	// falha). O script instancia a fachada real backend/db/cql_table.py.
	output := runPython(t, pythonFacadeInteropScript)
	if !strings.Contains(output, "PY_FACADE_INTEROP_OK") {
		t.Fatalf("interop Python sem marca de sucesso:\n%s", output)
	}

	// Vice-versa: escrito pela fachada Python, lido pelo path nativo CQL.
	res, err := NativeQuery(ctx, sess, schema,
		"campaign_id", "camp-interop", "post_id", "=", "", "",
		nil, map[string]interface{}{":skval": "py-facade"}, 0, nil, true, true)
	if err != nil {
		t.Fatalf("NativeQuery interop Python->Go: %v", err)
	}
	if len(res.Items) != 1 {
		t.Fatalf("esperado 1 item Python->Go, obtido %d", len(res.Items))
	}
	got := res.Items[0]
	if got["title"] != "from-python" || got["score"] != int64(11) {
		t.Fatalf("item Python->Go diverge: %#v", got)
	}
	if got["published_at"] != "2024-02-03T04:05:06+00:00" {
		t.Fatalf("timestamp Python->Go diverge: %#v", got["published_at"])
	}
}

func TestNativeFilterEvaluatorOffline(t *testing.T) {
	item := map[string]interface{}{"kind": "even", "seq": int64(4), "name": "post004"}
	ok, err := avaliaFiltroNativo("kind = :k AND seq >= :n", nil,
		map[string]interface{}{":k": "even", ":n": json.Number("4")}, item)
	if err != nil || !ok {
		t.Fatalf("filtro AND numerico: ok=%v err=%v", ok, err)
	}
	ok, err = avaliaFiltroNativo("begins_with(name, :p) OR kind = :other", nil,
		map[string]interface{}{":p": "post", ":other": "odd"}, item)
	if err != nil || !ok {
		t.Fatalf("filtro OR/begins_with: ok=%v err=%v", ok, err)
	}
	ok, err = avaliaFiltroNativo("NOT attribute_exists(missing)", nil, nil, item)
	if err != nil || !ok {
		t.Fatalf("filtro NOT/attribute_exists: ok=%v err=%v", ok, err)
	}
}
