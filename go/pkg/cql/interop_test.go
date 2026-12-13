package cql

// Aceite A4 — interoperabilidade byte-exact Go <-> Python contra o codec de
// producao (backend/db/cql_codec.py, carregado do worktree fiscald-deploy).
//
// Direcao 1: Go insere via PutItemCQL; Python le o attrs cru, decodifica com
// blob_loads do codec de producao e confere o item AttributeValue exato +
// colunas tipadas.
// Direcao 2: Python insere com blob_dumps + colunas tipadas; Go le via
// GetItemCQL e confere deep-equal — e o attrs cru lido do Cassandra e
// byte-identico ao blob que o Python escreveu.
//
// O python e o venv do engageriseapp com cassandra-driver. O teste so escreve
// no keyspace de teste engagerise_t037c, dropado no final.

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const pythonBin = "/home/marcus/Developer/engagerise/engageriseapp/.venv/bin/python"
const cqlCodecPath = "/home/marcus/Developer/engagerise/engageriseapp/.worktrees/fiscald-deploy/backend/db/cql_codec.py"

// pythonDirecao1 le a row que o Go escreveu e valida com o codec de producao.
const pythonDirecao1 = `
import importlib.util, json, sys
from datetime import datetime, timezone

spec = importlib.util.spec_from_file_location("cql_codec", "@@CODEC@@")
codec = importlib.util.module_from_spec(spec)
spec.loader.exec_module(codec)

from cassandra.cluster import Cluster
cluster = Cluster(["127.0.0.1"], port=19042)
sess = cluster.connect("engagerise_t037c")
rows = list(sess.execute("SELECT * FROM items_t037c WHERE pk = 'go@x.com' AND sk = '001'"))
assert len(rows) == 1, f"esperado 1 row, obtido {len(rows)}"
row = rows[0]

esperado_av = {
    "name": {"S": "Ada"},
    "age": {"N": "37"},
    "score": {"N": "3.14"},
    "active": {"BOOL": True},
    "tags": {"L": [{"S": "a"}, {"S": "b"}]},
    "meta": {"M": {"cor": {"S": "azul"}, "nivel": {"N": "2"}}},
}
decodificado = codec.blob_loads(row.attrs)
assert decodificado == esperado_av, f"blob_loads diverge:\\n{decodificado}\\n{esperado_av}"

# As colunas tipadas NAO entram no blob — particao do encode_item.
assert "pk" not in decodificado and "created_at" not in decodificado
# O driver devolve datetime naive em UTC (verdade medida da fachada).
assert row.created_at.replace(tzinfo=None) == datetime(2024, 1, 2, 3, 4, 5), row.created_at

# Byte-exact na volta: re-serializar o decodificado reproduz o blob cru.
reencode = codec.blob_dumps(decodificado, set())
assert reencode == row.attrs, f"blob nao e byte-exato na volta:\\n{reencode}\\n{row.attrs}"
cluster.shutdown()
print("DIRECAO1_OK attrs=" + row.attrs)
`

// pythonDirecao2 insere com blob_dumps do codec de producao + colunas tipadas.
const pythonDirecao2 = `
import importlib.util, json
from datetime import datetime, timezone

spec = importlib.util.spec_from_file_location("cql_codec", "@@CODEC@@")
codec = importlib.util.module_from_spec(spec)
spec.loader.exec_module(codec)

item_av = {
    "pk": {"S": "py@x.com"},
    "sk": {"S": "002"},
    "created_at": {"S": "2024-03-04T05:06:07+00:00"},
    "name": {"S": "Grace"},
    "age": {"N": "41"},
    "active": {"BOOL": False},
    "tags": {"L": [{"S": "x"}, {"S": "y"}]},
    "meta": {"M": {"cor": {"S": "verde"}, "nivel": {"N": "7"}}},
}
typed = {"pk", "sk", "created_at"}
blob = codec.blob_dumps(item_av, typed)

from cassandra.cluster import Cluster
cluster = Cluster(["127.0.0.1"], port=19042)
sess = cluster.connect("engagerise_t037c")
sess.execute(
    "INSERT INTO items_t037c (pk, sk, created_at, attrs) VALUES (%s, %s, %s, %s)",
    ("py@x.com", "002", datetime(2024, 3, 4, 5, 6, 7, tzinfo=timezone.utc), blob),
)
cluster.shutdown()
print("DIRECAO2_INSERT_OK attrs=" + blob)
`

func runPython(t *testing.T, script string) string {
	t.Helper()
	if _, err := os.Stat(pythonBin); err != nil {
		t.Fatalf("python do venv ausente: %v", err)
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "interop_probe.py")
	if err := os.WriteFile(path, []byte(script), 0o600); err != nil {
		t.Fatalf("escrever script: %v", err)
	}
	cmd := exec.Command(pythonBin, path)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("python falhou: %v\n%s", err, out)
	}
	return string(out)
}

func TestInteropByteExactPython(t *testing.T) {
	setupTestKeyspace(t)
	sess := liveSession(t, "engagerise_t037c")
	defer sess.Close()
	schema := discoverTestSchema(t, sess)
	ctx := context.Background()

	// ---- Direcao 1: Go escreve, Python le e valida byte-exact. ----
	item := map[string]interface{}{
		"pk":         "go@x.com",
		"sk":         "001",
		"created_at": "2024-01-02T03:04:05+00:00",
		"name":       "Ada",
		"age":        json.Number("37"),
		"score":      json.Number("3.14"),
		"active":     true,
		"tags":       []interface{}{"a", "b"},
		"meta":       map[string]interface{}{"cor": "azul", "nivel": json.Number("2")},
	}
	if err := PutItemCQL(ctx, sess, schema, item); err != nil {
		t.Fatalf("PutItemCQL: %v", err)
	}
	out1 := runPython(t, strings.ReplaceAll(pythonDirecao1, "@@CODEC@@", cqlCodecPath))
	if !strings.Contains(out1, "DIRECAO1_OK") {
		t.Errorf("direcao 1 sem marca de sucesso:\n%s", out1)
	} else {
		t.Logf("direcao 1 (Go->Python): %s", strings.TrimSpace(out1))
	}

	// ---- Direcao 2: Python escreve, Go le deep-equal + blob byte-exact. ----
	out2 := runPython(t, strings.ReplaceAll(pythonDirecao2, "@@CODEC@@", cqlCodecPath))
	if !strings.Contains(out2, "DIRECAO2_INSERT_OK") {
		t.Fatalf("direcao 2 sem marca de sucesso:\n%s", out2)
	}
	t.Logf("direcao 2 (Python->Go insert): %s", strings.TrimSpace(out2))
	blobPython := strings.TrimPrefix(strings.TrimSpace(out2), "DIRECAO2_INSERT_OK attrs=")

	keys := map[string]interface{}{"pk": "py@x.com", "sk": "002"}
	got, err := GetItemCQL(ctx, sess, schema, keys)
	if err != nil {
		t.Fatalf("GetItemCQL da row escrita pelo Python: %v", err)
	}
	want := map[string]interface{}{
		"pk":         "py@x.com",
		"sk":         "002",
		"created_at": "2024-03-04T05:06:07+00:00",
		"name":       "Grace",
		"age":        json.Number("41"),
		"active":     false,
		"tags":       []interface{}{"x", "y"},
		"meta":       map[string]interface{}{"cor": "verde", "nivel": json.Number("7")},
	}
	assertSemanticallyEqual(t, want, got)

	// O attrs cru no Cassandra e byte-identico ao blob que o Python escreveu.
	var rawAttrs string
	if err := sess.Query("SELECT attrs FROM items_t037c WHERE pk = 'py@x.com' AND sk = '002'").Scan(&rawAttrs); err != nil {
		t.Fatalf("SELECT attrs cru: %v", err)
	}
	if rawAttrs != blobPython {
		t.Errorf("attrs cru diverge do blob Python:\n obtido %s\nesperado %s", rawAttrs, blobPython)
	}
	t.Logf("direcao 2 blob byte-exact confirmado: %s", rawAttrs)
}
