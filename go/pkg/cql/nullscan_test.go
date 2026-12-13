package cql

import (
	"context"
	"strings"
	"testing"
)

// TestNullTypedColumnsScanLive cobre a distincao que MapScan perdia: NULL de
// coluna tipada e ausencia de atributo, enquanto zero-values gravados de
// verdade continuam presentes. O keyspace inteiro e criado/dropado pelo
// setupTestKeyspace compartilhado do pacote.
func TestNullTypedColumnsScanLive(t *testing.T) {
	setupTestKeyspace(t)
	sess := liveSession(t, "engagerise_t037c")
	defer sess.Close()

	if err := sess.Query(`CREATE TABLE IF NOT EXISTS nullscan_items (
		pk text,
		sk text,
		typed_text text,
		typed_int bigint,
		typed_bool boolean,
		typed_ts timestamp,
		attrs text,
		PRIMARY KEY ((pk), sk)
	)`).Exec(); err != nil {
		t.Fatalf("CREATE TABLE nullscan_items: %v", err)
	}
	schema, err := DiscoverSchema(sess, "engagerise_t037c", "nullscan_items")
	if err != nil {
		t.Fatalf("DiscoverSchema nullscan_items: %v", err)
	}
	ctx := context.Background()

	nullItem := map[string]interface{}{
		"pk":      "null-row",
		"sk":      "001",
		"untyped": "fica no blob",
	}
	if err := PutItemCQL(ctx, sess, schema, nullItem); err != nil {
		t.Fatalf("PutItemCQL null-row: %v", err)
	}
	nullKeys := map[string]interface{}{"pk": "null-row", "sk": "001"}
	gotNull, err := GetItemCQL(ctx, sess, schema, nullKeys)
	if err != nil {
		t.Fatalf("GetItemCQL null-row: %v", err)
	}
	for _, col := range []string{"typed_text", "typed_int", "typed_bool", "typed_ts"} {
		if valor, present := gotNull[col]; present {
			t.Errorf("NULL tipado %s materializou zero-value %v (%T); deveria estar ausente", col, valor, valor)
		}
	}
	if gotNull["untyped"] != "fica no blob" || gotNull["pk"] != "null-row" || gotNull["sk"] != "001" {
		t.Errorf("campos preservados divergem: %v", gotNull)
	}

	// O mesmo contrato vale no path generico de query/scan, que compartilha o
	// scanner nullable com GetItem.
	rows, err := SelectRows(ctx, sess, schema, []Filter{{Field: "pk", Operator: "=", Value: "null-row"}})
	if err != nil {
		t.Fatalf("SelectRows null-row: %v", err)
	}
	if len(rows) != 1 {
		t.Fatalf("SelectRows null-row: esperado 1 item, obtido %d", len(rows))
	}
	for _, col := range []string{"typed_text", "typed_int", "typed_bool", "typed_ts"} {
		if valor, present := rows[0][col]; present {
			t.Errorf("SelectRows: NULL tipado %s materializou %v (%T)", col, valor, valor)
		}
	}

	// Consistencia com o decoder nativo sobre a mesma row nullable: celulas
	// NULL ficam ausentes sem depender do atalho historico de zero-time.
	raw, found, err := selectRow(ctx, sess, schema, nullKeys, "leitura")
	if err != nil || !found {
		t.Fatalf("selectRow null-row: found=%v err=%v", found, err)
	}
	nativeAV, err := decodeRowAV(raw, schema)
	if err != nil {
		t.Fatalf("decodeRowAV null-row: %v", err)
	}
	for _, col := range []string{"typed_text", "typed_int", "typed_bool", "typed_ts"} {
		if valor, present := nativeAV[col]; present {
			t.Errorf("decodeRowAV: NULL tipado %s materializou %v", col, valor)
		}
	}

	// Zero-values gravados de verdade NAO podem ser confundidos com NULL:
	// string vazia, false, 0 e o timestamp ano 1 retornam presentes.
	zeroItem := map[string]interface{}{
		"pk":         "zero-row",
		"sk":         "001",
		"typed_text": "",
		"typed_int":  int64(0),
		"typed_bool": false,
		"typed_ts":   "0001-01-01T00:00:00+00:00",
	}
	if err := PutItemCQL(ctx, sess, schema, zeroItem); err != nil {
		t.Fatalf("PutItemCQL zero-row: %v", err)
	}
	gotZero, err := GetItemCQL(ctx, sess, schema, map[string]interface{}{"pk": "zero-row", "sk": "001"})
	if err != nil {
		t.Fatalf("GetItemCQL zero-row: %v", err)
	}
	if v, present := gotZero["typed_text"]; !present || v != "" {
		t.Errorf("typed_text zero-value: present=%v valor=%#v", present, v)
	}
	if v, present := gotZero["typed_int"]; !present || v != int64(0) {
		t.Errorf("typed_int zero-value: present=%v valor=%#v (%T)", present, v, v)
	}
	if v, present := gotZero["typed_bool"]; !present || v != false {
		t.Errorf("typed_bool zero-value: present=%v valor=%#v", present, v)
	}
	if v, present := gotZero["typed_ts"]; !present || v != "0001-01-01T00:00:00+00:00" {
		t.Errorf("typed_ts zero-value: present=%v valor=%#v", present, v)
	}
}

// TestInteropNullTypedColumnsPythonFacadeLive atravessa a fronteira real:
// a fachada Python de producao grava NULLs tipados; o path generico Go nao
// pode devolver zero-values. Na volta, Go grava NULLs e a fachada Python
// tambem le ausencia — o mesmo probe exigido para o achado, agora pareado.
func TestInteropNullTypedColumnsPythonFacadeLive(t *testing.T) {
	setupTestKeyspace(t)
	sess := liveSession(t, "engagerise_t037c")
	defer sess.Close()

	if err := sess.Query(`CREATE TABLE IF NOT EXISTS engagerise_webhook_events (
		event_id text,
		entry_id text,
		received_at timestamp,
		expires_at timestamp,
		attrs text,
		PRIMARY KEY ((event_id))
	)`).Exec(); err != nil {
		t.Fatalf("CREATE TABLE engagerise_webhook_events: %v", err)
	}
	schema, err := DiscoverSchema(sess, "engagerise_t037c", "engagerise_webhook_events")
	if err != nil {
		t.Fatalf("DiscoverSchema engagerise_webhook_events: %v", err)
	}
	ctx := context.Background()

	writePy := `
import os, sys
sys.path.insert(0, '/home/marcus/Developer/engagerise/engageriseapp/.worktrees/fiscald-deploy')
os.environ['CQL_HOSTS'] = '127.0.0.1'
os.environ['CQL_PORT'] = '19042'
os.environ['CQL_KEYSPACE'] = 'engagerise_t037c'
from backend.db import cql_table
table = cql_table.get_table('engagerise_webhook_events')
table.put_item(Item={'event_id': 'py-null-interop', 'note': 'python wrote me'})
print('PY_FACADE_PUT_OK')
`
	if out := runPython(t, writePy); strings.TrimSpace(out) != "PY_FACADE_PUT_OK" {
		t.Fatalf("escrita da fachada Python: saída inesperada %q", out)
	}

	gotPyWrite, err := GetItemCQL(ctx, sess, schema, map[string]interface{}{"event_id": "py-null-interop"})
	if err != nil {
		t.Fatalf("GetItemCQL py-null-interop: %v", err)
	}
	for _, col := range []string{"entry_id", "received_at", "expires_at"} {
		if valor, present := gotPyWrite[col]; present {
			t.Errorf("Python->Go: NULL tipado %s materializou %v (%T)", col, valor, valor)
		}
	}
	if gotPyWrite["event_id"] != "py-null-interop" || gotPyWrite["note"] != "python wrote me" {
		t.Errorf("Python->Go: campos preservados divergem: %v", gotPyWrite)
	}

	if err := PutItemCQL(ctx, sess, schema, map[string]interface{}{
		"event_id": "go-null-interop",
		"note":     "go wrote me",
	}); err != nil {
		t.Fatalf("PutItemCQL go-null-interop: %v", err)
	}
	readPy := `
import json, os, sys
sys.path.insert(0, '/home/marcus/Developer/engagerise/engageriseapp/.worktrees/fiscald-deploy')
os.environ['CQL_HOSTS'] = '127.0.0.1'
os.environ['CQL_PORT'] = '19042'
os.environ['CQL_KEYSPACE'] = 'engagerise_t037c'
from backend.db import cql_table
table = cql_table.get_table('engagerise_webhook_events')
item = table.get_item(Key={'event_id': 'go-null-interop'}).get('Item')
print('PY_FACADE_READ ' + json.dumps(item, sort_keys=True, separators=(',', ':')))
`
	out := runPython(t, readPy)
	want := `PY_FACADE_READ {"event_id":"go-null-interop","note":"go wrote me"}`
	if strings.TrimSpace(out) != want {
		t.Errorf("Go->Python fachada diverge:\n obtido %s\nesperado %s", strings.TrimSpace(out), want)
	}
}
