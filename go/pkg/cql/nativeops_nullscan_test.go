package cql

// NativeQuery agora compartilha o scan nullable de tableops.go: NULL de
// coluna tipada (published_at) nao pode materializar zero-value no item, e
// zero-values gravados de verdade continuam presentes. Roundtrip pareado com
// a fachada Python real nos dois sentidos.
//
// Assimetria de driver medida e documentada aqui: gocql marshalTimestamp
// codifica time.Time{} como byte slice vazio (nao como o bigint negativo do
// timestamp ano 1), forma que so o proprio gocql relê como zero time — a
// fachada Python le essa celula como None. Um zero time gravado de verdade
// (8 bytes, -62135596800000 ms) so entra na tabela pelo driver Python; o
// roundtrip abaixo usa exatamente esse caminho para provar que o scan
// nullable + decodeRowAV preservam o valor presente.

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func TestNativeQueryNullScanLive(t *testing.T) {
	setupNativeTestKeyspace(t)
	sess := liveNativeSession(t)
	defer sess.Close()
	schema := discoverNativeSchema(t, sess)
	ctx := context.Background()

	// Row com a coluna tipada published_at NULL (ausente no item) e row com
	// zero-values reais no blob attrs. O published_at "ano 1" escrito pelo
	// Go vaza como bytes vazios por comportamento do driver (ver cabecalho);
	// o zero-time real de verdade entra pela escrita Python mais abaixo.
	nullRow := campaignPost("camp-nullscan", "post-null", map[string]interface{}{
		"title": "sem published_at",
	})
	if err := NativePutItem(ctx, sess, schema, nullRow, "", nil, nil); err != nil {
		t.Fatalf("NativePutItem null-row: %v", err)
	}
	zeroRow := campaignPost("camp-nullscan", "post-zero", map[string]interface{}{
		"published_at": "0001-01-01T00:00:00+00:00",
		"title":        "",
		"score":        json.Number("0"),
		"active":       false,
	})
	if err := NativePutItem(ctx, sess, schema, zeroRow, "", nil, nil); err != nil {
		t.Fatalf("NativePutItem zero-row: %v", err)
	}

	query := func(skCond, skVal string) map[string]map[string]interface{} {
		t.Helper()
		res, err := NativeQuery(ctx, sess, schema,
			"campaign_id", "camp-nullscan", "post_id", skCond, "", "",
			nil, map[string]interface{}{":skval": skVal}, 0, nil, true, true)
		if err != nil {
			t.Fatalf("NativeQuery nullscan: %v", err)
		}
		bySK := map[string]map[string]interface{}{}
		for _, item := range res.Items {
			bySK[item["post_id"].(string)] = item
		}
		return bySK
	}

	bySK := query("begins_with", "post-null")
	nullItem := bySK["post-null"]
	if nullItem == nil {
		t.Fatalf("post-null ausente no resultado")
	}
	// NULL tipado: a chave published_at nao pode existir no item — antes da
	// troca o MapScan direto materializava o zero time como valor presente.
	if valor, present := nullItem["published_at"]; present {
		t.Errorf("NULL tipado published_at materializou zero-value %v (%T); deveria estar ausente", valor, valor)
	}
	if nullItem["title"] != "sem published_at" {
		t.Errorf("null-row title diverge: %#v", nullItem)
	}

	// Zero-values reais do blob NAO podem ser confundidos com NULL; o
	// published_at da row escrita pelo Go relê presente no path Go (forma
	// simetrica do driver — ver cabecalho).
	bySK = query("begins_with", "post-zero")
	zeroItem := bySK["post-zero"]
	if zeroItem == nil {
		t.Fatalf("post-zero ausente no resultado")
	}
	if v, present := zeroItem["published_at"]; !present || v != "0001-01-01T00:00:00+00:00" {
		t.Errorf("published_at zero-time (forma gocql): present=%v valor=%#v", present, v)
	}
	if v, present := zeroItem["title"]; !present || v != "" {
		t.Errorf("title zero-value: present=%v valor=%#v", present, v)
	}
	if v, present := zeroItem["score"]; !present || v != int64(0) {
		t.Errorf("score zero-value: present=%v valor=%#v (%T)", present, v, v)
	}
	if v, present := zeroItem["active"]; !present || v != false {
		t.Errorf("active zero-value: present=%v valor=%#v", present, v)
	}

	// Roundtrip com a fachada Python real. Ela grava: (1) row sem
	// published_at — NULL tipado de verdade; (2) row com published_at ano 1
	// pelo driver Python, que escreve o bigint negativo real — o zero time
	// genuino que o gocql nao grava. Ela tambem rele as rows escritas pelo
	// Go attestando ausencia do NULL e presenca dos zero-values de blob.
	pyScript := `
import sys
from datetime import datetime, timezone
sys.path.insert(0, "/home/marcus/Developer/engagerise/engageriseapp/.worktrees/fiscald-deploy")
from cassandra.cluster import Cluster
from backend.db.cql_table import CqlTable

cluster = Cluster(["127.0.0.1"], port=19042)
sess = cluster.connect("engagerise_t038b")
table = CqlTable(sess, "engagerise_t038b", "engagerise_campaign_posts")

table.put_item(Item={
    "campaign_id": "camp-nullscan",
    "post_id": "post-pynull",
    "title": "python sem published_at",
})
table.put_item(Item={
    "campaign_id": "camp-nullscan",
    "post_id": "post-pyzero",
    "published_at": "0001-01-01T00:00:00+00:00",
    "title": "python zero time real",
})

null_back = table.get_item(Key={"campaign_id": "camp-nullscan", "post_id": "post-null"}).get("Item")
assert null_back, "fachada Python nao leu post-null"
assert "published_at" not in null_back, null_back

zero_back = table.get_item(Key={"campaign_id": "camp-nullscan", "post_id": "post-zero"}).get("Item")
assert zero_back, "fachada Python nao leu post-zero"
assert zero_back["title"] == "", zero_back
assert zero_back["score"] == 0, zero_back
assert zero_back["active"] is False, zero_back

cluster.shutdown()
print("PY_NULLSCAN_ROUNDTRIP_OK")
`
	if out := runPython(t, pyScript); strings.TrimSpace(out) != "PY_NULLSCAN_ROUNDTRIP_OK" {
		t.Fatalf("roundtrip Python diverge:\n%s", out)
	}

	// Volta: a row NULL escrita pela fachada Python e lida pelo NativeQuery
	// sem materializar zero-value falso.
	bySK = query("=", "post-pynull")
	pyNull := bySK["post-pynull"]
	if pyNull == nil {
		t.Fatalf("post-pynull ausente no resultado")
	}
	if valor, present := pyNull["published_at"]; present {
		t.Errorf("Python->Go: NULL tipado published_at materializou %v (%T)", valor, valor)
	}
	if pyNull["title"] != "python sem published_at" {
		t.Errorf("Python->Go title diverge: %#v", pyNull)
	}

	// E o zero time genuino gravado pelo driver Python (bigint negativo real)
	// chega PRESENTE no NativeQuery — e exatamente este valor que o atalho
	// historico de omissao de zero-time em decodeRowAV descartava.
	bySK = query("=", "post-pyzero")
	pyZero := bySK["post-pyzero"]
	if pyZero == nil {
		t.Fatalf("post-pyzero ausente no resultado")
	}
	if v, present := pyZero["published_at"]; !present || v != "0001-01-01T00:00:00+00:00" {
		t.Errorf("Python->Go zero-time real: present=%v valor=%#v", present, v)
	}
	if pyZero["title"] != "python zero time real" {
		t.Errorf("Python->Go pyzero title diverge: %#v", pyZero)
	}
}
