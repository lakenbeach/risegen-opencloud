package cql

import (
	"errors"
	"reflect"
	"strings"
	"testing"
)

// Goldens gerados pelo Python REAL de producao
// (backend/db/cql_codec.py do worktree fiscald-deploy, interpretador
// engageriseapp/.venv) executando blob_dumps(item, set()) — captura exata
// da saida. Cada item Go abaixo e o equivalente canonico do item Python.
var goldens = []struct {
	nome string
	item map[string]interface{}
	blob string
}{
	{
		nome: "G1",
		item: map[string]interface{}{
			"pk":    map[string]interface{}{"S": "user#1"},
			"n":     map[string]interface{}{"N": "7"},
			"ativo": map[string]interface{}{"BOOL": true},
			"del":   map[string]interface{}{"NULL": true},
		},
		blob: `{"ativo":{"BOOL":true},"del":{"NULL":true},"n":{"N":"7"},"pk":{"S":"user#1"}}`,
	},
	{
		nome: "G2",
		item: map[string]interface{}{
			"titulo": map[string]interface{}{"S": "Açaí éção 😀 ñ"},
			"preco":  map[string]interface{}{"N": "12345678901234567890.123456789"},
		},
		blob: `{"preco":{"N":"12345678901234567890.123456789"},"titulo":{"S":"A\u00e7a\u00ed \u00e9\u00e7\u00e3o \ud83d\ude00 \u00f1"}}`,
	},
	{
		nome: "G3",
		item: map[string]interface{}{
			"bin":  map[string]interface{}{"B": []byte{0, 1, 2, 255, 254, 0xff, 0x80}},
			"bins": map[string]interface{}{"BS": [][]byte{{0x00, 0xff}, []byte("abc")}},
		},
		blob: `{"bin":{"B":"AAEC//7/gA=="},"bins":{"BS":["AP8=","YWJj"]}}`,
	},
	{
		nome: "G4",
		item: map[string]interface{}{
			"tags": map[string]interface{}{"SS": []string{"b", "a", "c"}},
			"nums": map[string]interface{}{"NS": []string{"3", "1", "2"}},
		},
		blob: `{"nums":{"NS":["3","1","2"]},"tags":{"SS":["b","a","c"]}}`,
	},
	{
		nome: "G5",
		item: map[string]interface{}{
			"lst": map[string]interface{}{"L": []interface{}{
				map[string]interface{}{"M": map[string]interface{}{
					"z": map[string]interface{}{"N": "1"},
					"a": map[string]interface{}{"L": []interface{}{
						map[string]interface{}{"S": "x"},
						map[string]interface{}{"NULL": true},
					}},
				}},
				map[string]interface{}{"BOOL": false},
			}},
			"m": map[string]interface{}{"M": map[string]interface{}{
				"k2": map[string]interface{}{"S": "v2"},
				"k1": map[string]interface{}{"S": "v1"},
			}},
		},
		blob: `{"lst":{"L":[{"M":{"a":{"L":[{"S":"x"},{"NULL":true}]},"z":{"N":"1"}}},{"BOOL":false}]},"m":{"M":{"k1":{"S":"v1"},"k2":{"S":"v2"}}}}`,
	},
}

// A4: golden byte-exact contra Python — BlobDumps do item equivalente produz
// a MESMA string byte-a-byte, e BlobLoads do golden devolve o item original.
func TestGoldensByteExatosPython(t *testing.T) {
	for _, g := range goldens {
		t.Run(g.nome+"_dumps", func(t *testing.T) {
			got, err := BlobDumps(g.item)
			if err != nil {
				t.Fatalf("BlobDumps: %v", err)
			}
			if got != g.blob {
				t.Errorf("BlobDumps diverge do golden Python:\n go: %s\n py: %s", got, g.blob)
			}
		})
		t.Run(g.nome+"_loads", func(t *testing.T) {
			item, err := BlobLoads(g.blob)
			if err != nil {
				t.Fatalf("BlobLoads: %v", err)
			}
			if !reflect.DeepEqual(item, g.item) {
				t.Errorf("BlobLoads(golden) diverge:\n obtido:   %#v\n esperado: %#v", item, g.item)
			}
		})
	}
}

// A3: round-trip — ≥15 items cobrindo TODOS os 10 tags, incluindo
// aninhamento L-de-M-de-L, base64 com bytes nao-UTF8, N decimal longo,
// string unicode com acentos e emoji.
func roundTripItems() map[string]map[string]interface{} {
	return map[string]map[string]interface{}{
		"S-simples":       {"S": "hello"},
		"S-unicode":       {"S": "Açaí éção 😀 ñ — ünïcodé"},
		"S-vazia":         {"S": ""},
		"S-controle":      {"S": "tab\tnewline\ncr\rbarra\\aspas\"del\x7f"},
		"N-inteiro":       {"N": "7"},
		"N-decimal-longo": {"N": "12345678901234567890.12345678901234567890123456789"},
		"N-negativo":      {"N": "-0.00000001"},
		"B-nao-utf8":      {"B": []byte{0x00, 0xff, 0xfe, 0x80, 0x7f, 0x01}},
		"B-vazio":         {"B": []byte{}},
		"BOOL-true":       {"BOOL": true},
		"BOOL-false":      {"BOOL": false},
		"NULL":            {"NULL": true},
		"SS":              {"SS": []string{"z", "a", "m", "açaí"}},
		"NS":              {"NS": []string{"3.14", "1", "2", "-7"}},
		"BS":              {"BS": [][]byte{{0x00, 0xff}, []byte("abc"), {0xde, 0xad, 0xbe, 0xef}}},
		"L-misto": {"L": []interface{}{
			map[string]interface{}{"S": "x"},
			map[string]interface{}{"N": "42"},
			map[string]interface{}{"NULL": true},
			map[string]interface{}{"BOOL": false},
			map[string]interface{}{"B": []byte{0x01, 0x02}},
		}},
		// Aninhamento L-de-M-de-L.
		"L-de-M-de-L": {"L": []interface{}{
			map[string]interface{}{"M": map[string]interface{}{
				"inner": map[string]interface{}{"L": []interface{}{
					map[string]interface{}{"M": map[string]interface{}{
						"deep": map[string]interface{}{"S": "😀"},
					}},
					map[string]interface{}{"SS": []string{"p", "q"}},
				}},
				"n": map[string]interface{}{"N": "99999999999999999999"},
			}},
		}},
		"M-profundo": {"M": map[string]interface{}{
			"k1": map[string]interface{}{"BS": [][]byte{{0x00}}},
			"k2": map[string]interface{}{"NS": []string{"5"}},
			"k3": map[string]interface{}{"M": map[string]interface{}{
				"k4": map[string]interface{}{"NULL": true},
			}},
		}},
	}
}

func TestRoundTrip(t *testing.T) {
	items := roundTripItems()
	if len(items) < 15 {
		t.Fatalf("tabela de round-trip tem %d items, minimo 15", len(items))
	}
	cobertura := map[string]bool{}
	for nome, av := range items {
		for tag := range av {
			cobertura[tag] = true
		}
		blob, err := BlobDumps(map[string]interface{}{"attr": av})
		if err != nil {
			t.Fatalf("%s: BlobDumps: %v", nome, err)
		}
		back, err := BlobLoads(blob)
		if err != nil {
			t.Fatalf("%s: BlobLoads: %v", nome, err)
		}
		want := map[string]interface{}{"attr": av}
		if !reflect.DeepEqual(back, want) {
			t.Errorf("%s: round-trip diverge:\n blob:     %s\n obtido:   %#v\n esperado: %#v", nome, blob, back, want)
		}
	}
	for _, tag := range []string{"S", "N", "B", "BOOL", "NULL", "SS", "NS", "BS", "L", "M"} {
		if !cobertura[tag] {
			t.Errorf("tag %s sem cobertura na tabela de round-trip", tag)
		}
	}
}

// Round-trip do item completo (varios atributos no mesmo blob).
func TestRoundTripItemCompleto(t *testing.T) {
	item := map[string]interface{}{}
	for nome, av := range roundTripItems() {
		item[nome] = av
	}
	blob, err := BlobDumps(item)
	if err != nil {
		t.Fatalf("BlobDumps: %v", err)
	}
	back, err := BlobLoads(blob)
	if err != nil {
		t.Fatalf("BlobLoads: %v", err)
	}
	if !reflect.DeepEqual(back, item) {
		t.Errorf("round-trip do item completo diverge:\nobtido:   %#v\nesperado: %#v", back, item)
	}
}

// Item vazio serializa como '{}' — invariante do encode_item Python
// (attrs nunca e None).
func TestBlobVazio(t *testing.T) {
	blob, err := BlobDumps(map[string]interface{}{})
	if err != nil {
		t.Fatalf("BlobDumps: %v", err)
	}
	if blob != "{}" {
		t.Errorf("blob vazio: obtido %q, esperado %q", blob, "{}")
	}
	back, err := BlobLoads("{}")
	if err != nil {
		t.Fatalf("BlobLoads: %v", err)
	}
	if len(back) != 0 {
		t.Errorf("BlobLoads('{}') nao vazio: %#v", back)
	}
}

func TestPythonValue(t *testing.T) {
	// N permanece string — nunca float.
	v, err := PythonValue(map[string]interface{}{"N": "12345678901234567890.123456789"})
	if err != nil {
		t.Fatalf("PythonValue N: %v", err)
	}
	if s, ok := v.(string); !ok || s != "12345678901234567890.123456789" {
		t.Errorf("N nao permaneceu string: %#v", v)
	}

	v, err = PythonValue(map[string]interface{}{"NULL": true})
	if err != nil || v != nil {
		t.Errorf("NULL: v=%#v err=%v", v, err)
	}

	v, err = PythonValue(map[string]interface{}{"BOOL": true})
	if err != nil || v != true {
		t.Errorf("BOOL: v=%#v err=%v", v, err)
	}

	// Set deduplica e ordena (frozenset deterministico).
	v, err = PythonValue(map[string]interface{}{"SS": []string{"b", "a", "b"}})
	if err != nil {
		t.Fatalf("PythonValue SS: %v", err)
	}
	if !reflect.DeepEqual(v, []string{"a", "b"}) {
		t.Errorf("SS: %#v", v)
	}

	// M recursivo.
	v, err = PythonValue(map[string]interface{}{"M": map[string]interface{}{
		"inner": map[string]interface{}{"N": "7"},
	}})
	if err != nil {
		t.Fatalf("PythonValue M: %v", err)
	}
	if !reflect.DeepEqual(v, map[string]interface{}{"inner": "7"}) {
		t.Errorf("M: %#v", v)
	}
}

func TestAttributeValue(t *testing.T) {
	casos := []struct {
		raw  interface{}
		want map[string]interface{}
	}{
		{nil, map[string]interface{}{"NULL": true}},
		{true, map[string]interface{}{"BOOL": true}},
		{[]byte{1, 2}, map[string]interface{}{"B": []byte{1, 2}}},
		{"txt", map[string]interface{}{"S": "txt"}},
		{42, map[string]interface{}{"N": "42"}},
		{int64(-7), map[string]interface{}{"N": "-7"}},
		{uint64(9), map[string]interface{}{"N": "9"}},
		{1.5, map[string]interface{}{"N": "1.5"}},
		{1.0, map[string]interface{}{"N": "1.0"}}, // repr do Python: sempre com '.'
	}
	for _, c := range casos {
		got, err := AttributeValue(c.raw)
		if err != nil {
			t.Fatalf("AttributeValue(%#v): %v", c.raw, err)
		}
		if !reflect.DeepEqual(got, c.want) {
			t.Errorf("AttributeValue(%#v): obtido %#v, esperado %#v", c.raw, got, c.want)
		}
	}
}

// Tag desconhecido levanta erro cujo codigo estavel e "tipo_desconhecido".
func TestErrTipoDesconhecido(t *testing.T) {
	av := map[string]interface{}{"ZZZ": "x"}
	for _, operacao := range []string{"dumps", "python_value"} {
		var err error
		if operacao == "dumps" {
			_, err = BlobDumps(map[string]interface{}{"a": av})
		} else {
			_, err = PythonValue(av)
		}
		if err == nil {
			t.Fatalf("%s com tag desconhecido nao falhou", operacao)
		}
		if !errors.Is(err, ErrTipoDesconhecido) {
			t.Errorf("%s: erro %v nao encadeia ErrTipoDesconhecido", operacao, err)
		}
		if !strings.Contains(err.Error(), "tipo_desconhecido") {
			t.Errorf("%s: mensagem %q sem codigo tipo_desconhecido", operacao, err.Error())
		}
	}
}

// Aplicacao de '<' '>' '&': Python NAO escapa; Go json.Marshal escaparia.
func TestCaracteresHTMLNaoEscapam(t *testing.T) {
	blob, err := BlobDumps(map[string]interface{}{"a": map[string]interface{}{"S": "<b>&</b>"}})
	if err != nil {
		t.Fatalf("BlobDumps: %v", err)
	}
	if !strings.Contains(blob, "<b>&</b>") {
		t.Errorf("caracteres HTML escapados indevidamente: %s", blob)
	}
	if strings.Contains(blob, `\u003c`) {
		t.Errorf("escaping estilo Go detectado: %s", blob)
	}
}
