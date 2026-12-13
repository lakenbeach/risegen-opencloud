package cql

// Goldens gerados executando o Python real de producao:
//   cd /tmp && PYTHONPATH=/home/marcus/Developer/engagerise/engageriseapp/.worktrees/fiscald-deploy \
//     /home/marcus/Developer/engagerise/engageriseapp/.venv/bin/python /tmp/gen_t038a_goldens.py
// O gerador chamou backend.db.cql_expressions.traduzir_chave,
// traduzir_condicao e traduzir_atualizacao e serializou a dataclass Traducao
// completa (CQL nullable, binds, tipadas, em_attrs, verbos e flags) ou
// ExpressaoRecusada.code/message. Nenhum caso foi escrito a mao no Go.

import (
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
)

type goldenTraducao struct {
	CQL           *string  `json:"cql"`
	Binds         []string `json:"binds"`
	Tipadas       []string `json:"tipadas"`
	EmAttrs       []string `json:"em_attrs"`
	Verbos        []string `json:"verbos"`
	Condicional   bool     `json:"condicional"`
	TabelaCounter bool     `json:"tabela_counter"`
}

type goldenCase struct {
	ID       string            `json:"id"`
	Fn       string            `json:"fn"`
	Expr     string            `json:"expr"`
	Names    map[string]string `json:"names"`
	Table    string            `json:"table"`
	Chave    bool              `json:"chave"`
	Operacao string            `json:"operacao"`
	OK       bool              `json:"ok"`
	Out      goldenTraducao    `json:"out"`
	Code     string            `json:"code"`
	Message  string            `json:"message"`
}

func carregarGoldens(t *testing.T) []goldenCase {
	t.Helper()
	var casos []goldenCase
	if err := json.Unmarshal([]byte(goldensPythonJSON), &casos); err != nil {
		t.Fatalf("goldens JSON invalido: %v", err)
	}
	if len(casos) < 25 {
		t.Fatalf("goldens insuficientes: %d < 25", len(casos))
	}
	return casos
}

func executarGolden(tc goldenCase) (Traducao, error) {
	switch tc.Fn {
	case "chave":
		return TraduzirChave(tc.Expr, tc.Names, tc.Table)
	case "condicao":
		return TraduzirCondicao(tc.Expr, tc.Names, tc.Table, tc.Chave, tc.Operacao)
	case "atualizacao":
		return TraduzirAtualizacao(tc.Expr, tc.Names, tc.Table)
	default:
		return Traducao{}, errors.New("fn de golden desconhecida: " + tc.Fn)
	}
}

func compararCQL(t *testing.T, id string, got, want *string) {
	t.Helper()
	if (got == nil) != (want == nil) {
		t.Errorf("%s: CQL nil mismatch: got %#v want %#v", id, got, want)
		return
	}
	if got != nil && *got != *want {
		t.Errorf("%s: CQL got %q want %q", id, *got, *want)
	}
}

func TestGoldensPythonRealByteIdenticos(t *testing.T) {
	casos := carregarGoldens(t)
	for _, tc := range casos {
		t.Run(tc.ID, func(t *testing.T) {
			got, err := executarGolden(tc)
			if tc.OK {
				if err != nil {
					t.Fatalf("erro inesperado: %v", err)
				}
				compararCQL(t, tc.ID, got.CQL, tc.Out.CQL)
				if !reflect.DeepEqual(got.Binds, tc.Out.Binds) {
					t.Errorf("binds got %#v want %#v", got.Binds, tc.Out.Binds)
				}
				if !reflect.DeepEqual(got.Tipadas, tc.Out.Tipadas) {
					t.Errorf("tipadas got %#v want %#v", got.Tipadas, tc.Out.Tipadas)
				}
				if !reflect.DeepEqual(got.EmAttrs, tc.Out.EmAttrs) {
					t.Errorf("em_attrs got %#v want %#v", got.EmAttrs, tc.Out.EmAttrs)
				}
				if !reflect.DeepEqual(got.Verbos, tc.Out.Verbos) {
					t.Errorf("verbos got %#v want %#v", got.Verbos, tc.Out.Verbos)
				}
				if got.Condicional != tc.Out.Condicional {
					t.Errorf("condicional got %v want %v", got.Condicional, tc.Out.Condicional)
				}
				if got.TabelaCounter != tc.Out.TabelaCounter {
					t.Errorf("tabela_counter got %v want %v", got.TabelaCounter, tc.Out.TabelaCounter)
				}
				return
			}

			if err == nil {
				t.Fatalf("recusa esperada %s, obtida traducao %#v", tc.Code, got)
			}
			if !errors.Is(err, ErrExpressaoRecusada) {
				t.Fatalf("erro nao classificado como ErrExpressaoRecusada: %T %v", err, err)
			}
			var recusada *ExpressaoRecusada
			if !errors.As(err, &recusada) {
				t.Fatalf("errors.As falhou: %T %v", err, err)
			}
			if recusada.Code != tc.Code {
				t.Errorf("code got %q want %q", recusada.Code, tc.Code)
			}
			if err.Error() != tc.Message {
				t.Errorf("message got %q want %q", err.Error(), tc.Message)
			}
		})
	}
}

func TestCoberturaExplicitaDosCodigosPython(t *testing.T) {
	// Lista fechada copiada de _CODIGOS no Python autoritativo. A4: cada
	// codigo tem pelo menos um golden de recusa executado no Python real.
	codigosPython := []string{
		"fora_de_escopo",
		"add_misturado",
		"add_fora_de_counter",
		"names_incompleto",
		"operador_invalido",
		"allow_filtering_necessario",
		"clustering_descontinuo",
		"lwt_em_counter",
		"tabela_desconhecida",
	}
	casos := carregarGoldens(t)
	cobertos := map[string]int{}
	for _, tc := range casos {
		if !tc.OK {
			cobertos[tc.Code]++
		}
	}
	for _, code := range codigosPython {
		if cobertos[code] == 0 {
			t.Errorf("codigo %s sem golden de recusa", code)
		}
	}
	if len(codigosPython) != 9 {
		t.Fatalf("lista fechada mudou: %d codigos", len(codigosPython))
	}
}

func TestDDLMapCensusEGeracaoDocumentada(t *testing.T) {
	// ddlmap.go foi gerado offline executando este extrato Python real:
	//   from backend.db.schema import DDL
	//   from backend.db.cql_expressions import _colunas_de, _chave_de
	// e emitindo Columns/Partition/Clustering para cada CREATE TABLE do DDL.
	// A escolha do mapa pre-computado preserva a extracao autoritativa sem
	// reimplementar um parser de DDL no runtime Go.
	if len(ddlCongelado) != 51 {
		t.Fatalf("censo got %d want 51", len(ddlCongelado))
	}
	total := 0
	for tabela, info := range ddlCongelado {
		if len(info.Columns) < 2 {
			t.Errorf("%s: colunas %d < 2", tabela, len(info.Columns))
		}
		if len(info.Partition) != 1 {
			t.Errorf("%s: partition %#v", tabela, info.Partition)
		}
		total += len(info.Columns)
	}
	if total < 70 {
		t.Errorf("total colunas got %d want >= 70", total)
	}
	for _, obrigatoria := range []string{
		"engagerise_counters",
		"engagerise_migrations",
		"engagerise_content_by_status",
		"engagerise_campaigns_by_flag",
		"engagerise_webhook_endpoints_by_retry",
		"engagerise_content_schedules_enabled",
	} {
		if _, ok := ddlCongelado[obrigatoria]; !ok {
			t.Errorf("tabela obrigatoria ausente: %s", obrigatoria)
		}
	}
}

func TestColunasTipadasESemanticaNil(t *testing.T) {
	cols, err := ColunasTipadas("engagerise_portfolios")
	if err != nil {
		t.Fatalf("ColunasTipadas: %v", err)
	}
	wantCols := map[string]struct{}{
		"user_email": {}, "portfolio_id": {}, "created_at": {}, "attrs": {},
	}
	if !reflect.DeepEqual(cols, wantCols) {
		t.Errorf("colunas got %#v want %#v", cols, wantCols)
	}

	got, err := TraduzirAtualizacao("SET #name = :n", map[string]string{"#name": "name"}, "engagerise_campaigns")
	if err != nil {
		t.Fatalf("traducao attrs: %v", err)
	}
	if got.CQL != nil {
		t.Errorf("CQL residual attrs deveria ser nil/None, got %q", *got.CQL)
	}
	if !reflect.DeepEqual(got.EmAttrs, []string{"name"}) {
		t.Errorf("em_attrs got %#v", got.EmAttrs)
	}
}

func TestTraduzirCondicaoDefaultUpdateItemEDeterminismo(t *testing.T) {
	// O quarto argumento false com operacao omitida usa o default update_item,
	// como a assinatura keyword-only do Python.
	first, err := TraduzirCondicao("#st <> :s", map[string]string{"#st": "status"}, "engagerise_campaigns", false)
	if err != nil {
		t.Fatalf("condicao default: %v", err)
	}
	for i := 0; i < 4; i++ {
		again, err := TraduzirCondicao("#st <> :s", map[string]string{"#st": "status"}, "engagerise_campaigns", false)
		if err != nil {
			t.Fatalf("repeticao %d: %v", i, err)
		}
		if !reflect.DeepEqual(first, again) {
			t.Fatalf("nao deterministico: %#v vs %#v", first, again)
		}
	}
	if first.CQL == nil || *first.CQL != "IF status != ?" {
		t.Errorf("CQL got %#v", first.CQL)
	}
}

func TestSaidaNaoUsaFilteringOuNullSQL(t *testing.T) {
	saidas := []Traducao{}
	for _, par := range [][3]string{
		{"#pk = :pk AND #ck > :last", "engagerise_portfolios", "chave"},
		{"begins_with(#ck, :p)", "engagerise_portfolios", "chave"},
	} {
		nomes := map[string]string{"#pk": "user_email", "#ck": "portfolio_id"}
		tr, err := TraduzirChave(par[0], nomes, par[1])
		if err != nil {
			t.Fatalf("%s: %v", par[0], err)
		}
		saidas = append(saidas, tr)
	}
	tr, err := TraduzirAtualizacao("SET #st = :s", map[string]string{"#st": "status"}, "engagerise_campaigns")
	if err != nil {
		t.Fatalf("set: %v", err)
	}
	saidas = append(saidas, tr)
	for _, traducao := range saidas {
		if traducao.CQL == nil {
			continue
		}
		if strings.Contains(*traducao.CQL, "ALLOW FILTERING") || strings.Contains(*traducao.CQL, "IS NULL") || strings.Contains(*traducao.CQL, "IS NOT NULL") {
			t.Errorf("fragmento proibido em %q", *traducao.CQL)
		}
	}
}

const goldensPythonJSON = `
[
  {
    "chave": false,
    "expr": "#pk = :pk",
    "fn": "chave",
    "id": "key_pk_eq",
    "names": {
      "#pk": "email"
    },
    "ok": true,
    "operacao": "update_item",
    "out": {
      "binds": [
        ":pk"
      ],
      "condicional": false,
      "cql": "WHERE email = ?",
      "em_attrs": [],
      "tabela_counter": false,
      "tipadas": [
        "email"
      ],
      "verbos": []
    },
    "table": "engagerise_users"
  },
  {
    "chave": false,
    "expr": "#pk = :pk AND #ck > :last",
    "fn": "chave",
    "id": "key_pk_ck_gt",
    "names": {
      "#ck": "portfolio_id",
      "#pk": "user_email"
    },
    "ok": true,
    "operacao": "update_item",
    "out": {
      "binds": [
        ":pk",
        ":last"
      ],
      "condicional": false,
      "cql": "WHERE user_email = ? AND portfolio_id > ?",
      "em_attrs": [],
      "tabela_counter": false,
      "tipadas": [
        "user_email",
        "portfolio_id"
      ],
      "verbos": []
    },
    "table": "engagerise_portfolios"
  },
  {
    "chave": false,
    "expr": "begins_with(#ck, :p)",
    "fn": "chave",
    "id": "key_begins_only",
    "names": {
      "#ck": "portfolio_id"
    },
    "ok": true,
    "operacao": "update_item",
    "out": {
      "binds": [
        ":p",
        ":q"
      ],
      "condicional": false,
      "cql": "WHERE portfolio_id >= ? AND portfolio_id < ?",
      "em_attrs": [],
      "tabela_counter": false,
      "tipadas": [
        "portfolio_id"
      ],
      "verbos": []
    },
    "table": "engagerise_portfolios"
  },
  {
    "chave": false,
    "expr": "#pid = :pid AND begins_with(#ik, :ik)",
    "fn": "chave",
    "id": "key_pk_begins_catalog",
    "names": {
      "#ik": "item_key",
      "#pid": "portfolio_id"
    },
    "ok": true,
    "operacao": "update_item",
    "out": {
      "binds": [
        ":pid",
        ":ik",
        ":il"
      ],
      "condicional": false,
      "cql": "WHERE portfolio_id = ? AND item_key >= ? AND item_key < ?",
      "em_attrs": [],
      "tabela_counter": false,
      "tipadas": [
        "portfolio_id",
        "item_key"
      ],
      "verbos": []
    },
    "table": "engagerise_catalog_items"
  },
  {
    "chave": false,
    "expr": "#pk = :pk AND #c1 = :a AND #c2 = :b AND #c3 = :c",
    "fn": "chave",
    "id": "key_all_clustering",
    "names": {
      "#c1": "scheduled_at",
      "#c2": "portfolio_id",
      "#c3": "content_sk",
      "#pk": "status"
    },
    "ok": true,
    "operacao": "update_item",
    "out": {
      "binds": [
        ":pk",
        ":a",
        ":b",
        ":c"
      ],
      "condicional": false,
      "cql": "WHERE status = ? AND scheduled_at = ? AND portfolio_id = ? AND content_sk = ?",
      "em_attrs": [],
      "tabela_counter": false,
      "tipadas": [
        "status",
        "scheduled_at",
        "portfolio_id",
        "content_sk"
      ],
      "verbos": []
    },
    "table": "engagerise_content_by_status"
  },
  {
    "chave": false,
    "expr": "#ck < :v",
    "fn": "chave",
    "id": "key_lt",
    "names": {
      "#ck": "portfolio_id"
    },
    "ok": true,
    "operacao": "update_item",
    "out": {
      "binds": [
        ":v"
      ],
      "condicional": false,
      "cql": "WHERE portfolio_id < ?",
      "em_attrs": [],
      "tabela_counter": false,
      "tipadas": [
        "portfolio_id"
      ],
      "verbos": []
    },
    "table": "engagerise_portfolios"
  },
  {
    "chave": false,
    "expr": "#ck <= :v",
    "fn": "chave",
    "id": "key_le",
    "names": {
      "#ck": "portfolio_id"
    },
    "ok": true,
    "operacao": "update_item",
    "out": {
      "binds": [
        ":v"
      ],
      "condicional": false,
      "cql": "WHERE portfolio_id <= ?",
      "em_attrs": [],
      "tabela_counter": false,
      "tipadas": [
        "portfolio_id"
      ],
      "verbos": []
    },
    "table": "engagerise_portfolios"
  },
  {
    "chave": false,
    "expr": "#ck > :v",
    "fn": "chave",
    "id": "key_gt",
    "names": {
      "#ck": "portfolio_id"
    },
    "ok": true,
    "operacao": "update_item",
    "out": {
      "binds": [
        ":v"
      ],
      "condicional": false,
      "cql": "WHERE portfolio_id > ?",
      "em_attrs": [],
      "tabela_counter": false,
      "tipadas": [
        "portfolio_id"
      ],
      "verbos": []
    },
    "table": "engagerise_portfolios"
  },
  {
    "chave": false,
    "expr": "#ck >= :v",
    "fn": "chave",
    "id": "key_ge",
    "names": {
      "#ck": "portfolio_id"
    },
    "ok": true,
    "operacao": "update_item",
    "out": {
      "binds": [
        ":v"
      ],
      "condicional": false,
      "cql": "WHERE portfolio_id >= ?",
      "em_attrs": [],
      "tabela_counter": false,
      "tipadas": [
        "portfolio_id"
      ],
      "verbos": []
    },
    "table": "engagerise_portfolios"
  },
  {
    "chave": false,
    "expr": "#ck <> :v",
    "fn": "chave",
    "id": "key_ne",
    "names": {
      "#ck": "portfolio_id"
    },
    "ok": true,
    "operacao": "update_item",
    "out": {
      "binds": [
        ":v"
      ],
      "condicional": false,
      "cql": "WHERE portfolio_id <> ?",
      "em_attrs": [],
      "tabela_counter": false,
      "tipadas": [
        "portfolio_id"
      ],
      "verbos": []
    },
    "table": "engagerise_portfolios"
  },
  {
    "chave": false,
    "expr": "#ck > :last",
    "fn": "chave",
    "id": "key_ck_no_partition",
    "names": {
      "#ck": "portfolio_id"
    },
    "ok": true,
    "operacao": "update_item",
    "out": {
      "binds": [
        ":last"
      ],
      "condicional": false,
      "cql": "WHERE portfolio_id > ?",
      "em_attrs": [],
      "tabela_counter": false,
      "tipadas": [
        "portfolio_id"
      ],
      "verbos": []
    },
    "table": "engagerise_portfolios"
  },
  {
    "chave": false,
    "expr": "#pk = :pk and #ck = :ck",
    "fn": "chave",
    "id": "key_and_lowercase",
    "names": {
      "#ck": "portfolio_id",
      "#pk": "user_email"
    },
    "ok": true,
    "operacao": "update_item",
    "out": {
      "binds": [
        ":pk",
        ":ck"
      ],
      "condicional": false,
      "cql": "WHERE user_email = ? AND portfolio_id = ?",
      "em_attrs": [],
      "tabela_counter": false,
      "tipadas": [
        "user_email",
        "portfolio_id"
      ],
      "verbos": []
    },
    "table": "engagerise_portfolios"
  },
  {
    "chave": false,
    "expr": "#cid = :cid AND begins_with(#msk, :msk)",
    "fn": "chave",
    "id": "key_begins_successor_msk",
    "names": {
      "#cid": "campaign_id",
      "#msk": "mention_sk"
    },
    "ok": true,
    "operacao": "update_item",
    "out": {
      "binds": [
        ":cid",
        ":msk",
        ":msl"
      ],
      "condicional": false,
      "cql": "WHERE campaign_id = ? AND mention_sk >= ? AND mention_sk < ?",
      "em_attrs": [],
      "tabela_counter": false,
      "tipadas": [
        "campaign_id",
        "mention_sk"
      ],
      "verbos": []
    },
    "table": "engagerise_campaign_mentions"
  },
  {
    "chave": false,
    "code": "operador_invalido",
    "expr": "#pk IN (:a)",
    "fn": "chave",
    "id": "key_in_recusa",
    "message": "operador_invalido: IN",
    "names": {
      "#pk": "email"
    },
    "ok": false,
    "operacao": "update_item",
    "table": "engagerise_users"
  },
  {
    "chave": false,
    "code": "operador_invalido",
    "expr": "#pk = :pk AND #ck BETWEEN :a AND :b",
    "fn": "chave",
    "id": "key_between_recusa",
    "message": "operador_invalido: BETWEEN",
    "names": {
      "#ck": "portfolio_id",
      "#pk": "user_email"
    },
    "ok": false,
    "operacao": "update_item",
    "table": "engagerise_portfolios"
  },
  {
    "chave": false,
    "code": "operador_invalido",
    "expr": "#pk = :pk OR #ck = :ck",
    "fn": "chave",
    "id": "key_or_recusa",
    "message": "operador_invalido: #ck",
    "names": {
      "#ck": "portfolio_id",
      "#pk": "user_email"
    },
    "ok": false,
    "operacao": "update_item",
    "table": "engagerise_portfolios"
  },
  {
    "chave": false,
    "expr": "attribute_not_exists(#sk)",
    "fn": "condicao",
    "id": "cond_attr_not_exists_typed",
    "names": {
      "#sk": "link_sk"
    },
    "ok": true,
    "operacao": "update_item",
    "out": {
      "binds": [],
      "condicional": true,
      "cql": "IF link_sk = null",
      "em_attrs": [],
      "tabela_counter": false,
      "tipadas": [
        "link_sk"
      ],
      "verbos": []
    },
    "table": "engagerise_portfolio_links"
  },
  {
    "chave": false,
    "expr": "attribute_exists(#su)",
    "fn": "condicao",
    "id": "cond_attr_exists_typed",
    "names": {
      "#su": "story_url"
    },
    "ok": true,
    "operacao": "update_item",
    "out": {
      "binds": [],
      "condicional": true,
      "cql": "IF story_url != null",
      "em_attrs": [],
      "tabela_counter": false,
      "tipadas": [
        "story_url"
      ],
      "verbos": []
    },
    "table": "engagerise_campaign_mentions"
  },
  {
    "chave": false,
    "expr": "attribute_not_exists(#used)",
    "fn": "condicao",
    "id": "cond_attr_not_exists_attrs",
    "names": {
      "#used": "used"
    },
    "ok": true,
    "operacao": "update_item",
    "out": {
      "binds": [],
      "condicional": true,
      "cql": null,
      "em_attrs": [
        "used"
      ],
      "tabela_counter": false,
      "tipadas": [],
      "verbos": []
    },
    "table": "engagerise_oauth_codes"
  },
  {
    "chave": false,
    "expr": "attribute_exists(#used)",
    "fn": "condicao",
    "id": "cond_attr_exists_attrs",
    "names": {
      "#used": "used"
    },
    "ok": true,
    "operacao": "update_item",
    "out": {
      "binds": [],
      "condicional": true,
      "cql": null,
      "em_attrs": [
        "used"
      ],
      "tabela_counter": false,
      "tipadas": [],
      "verbos": []
    },
    "table": "engagerise_oauth_codes"
  },
  {
    "chave": false,
    "expr": "#st = :s",
    "fn": "condicao",
    "id": "cond_eq",
    "names": {
      "#st": "status"
    },
    "ok": true,
    "operacao": "update_item",
    "out": {
      "binds": [
        ":s"
      ],
      "condicional": true,
      "cql": "IF status = ?",
      "em_attrs": [],
      "tabela_counter": false,
      "tipadas": [
        "status"
      ],
      "verbos": []
    },
    "table": "engagerise_campaigns"
  },
  {
    "chave": false,
    "expr": "#st < :s",
    "fn": "condicao",
    "id": "cond_lt",
    "names": {
      "#st": "status"
    },
    "ok": true,
    "operacao": "update_item",
    "out": {
      "binds": [
        ":s"
      ],
      "condicional": true,
      "cql": "IF status < ?",
      "em_attrs": [],
      "tabela_counter": false,
      "tipadas": [
        "status"
      ],
      "verbos": []
    },
    "table": "engagerise_campaigns"
  },
  {
    "chave": false,
    "expr": "#st <= :s",
    "fn": "condicao",
    "id": "cond_le",
    "names": {
      "#st": "status"
    },
    "ok": true,
    "operacao": "update_item",
    "out": {
      "binds": [
        ":s"
      ],
      "condicional": true,
      "cql": "IF status <= ?",
      "em_attrs": [],
      "tabela_counter": false,
      "tipadas": [
        "status"
      ],
      "verbos": []
    },
    "table": "engagerise_campaigns"
  },
  {
    "chave": false,
    "expr": "#st > :s",
    "fn": "condicao",
    "id": "cond_gt",
    "names": {
      "#st": "status"
    },
    "ok": true,
    "operacao": "update_item",
    "out": {
      "binds": [
        ":s"
      ],
      "condicional": true,
      "cql": "IF status > ?",
      "em_attrs": [],
      "tabela_counter": false,
      "tipadas": [
        "status"
      ],
      "verbos": []
    },
    "table": "engagerise_campaigns"
  },
  {
    "chave": false,
    "expr": "#st >= :s",
    "fn": "condicao",
    "id": "cond_ge",
    "names": {
      "#st": "status"
    },
    "ok": true,
    "operacao": "update_item",
    "out": {
      "binds": [
        ":s"
      ],
      "condicional": true,
      "cql": "IF status >= ?",
      "em_attrs": [],
      "tabela_counter": false,
      "tipadas": [
        "status"
      ],
      "verbos": []
    },
    "table": "engagerise_campaigns"
  },
  {
    "chave": false,
    "expr": "#st <> :s",
    "fn": "condicao",
    "id": "cond_ne_rewrite",
    "names": {
      "#st": "status"
    },
    "ok": true,
    "operacao": "update_item",
    "out": {
      "binds": [
        ":s"
      ],
      "condicional": true,
      "cql": "IF status != ?",
      "em_attrs": [],
      "tabela_counter": false,
      "tipadas": [
        "status"
      ],
      "verbos": []
    },
    "table": "engagerise_campaigns"
  },
  {
    "chave": false,
    "expr": "#name = :n",
    "fn": "condicao",
    "id": "cond_eq_attrs",
    "names": {
      "#name": "name"
    },
    "ok": true,
    "operacao": "update_item",
    "out": {
      "binds": [],
      "condicional": true,
      "cql": null,
      "em_attrs": [
        "name"
      ],
      "tabela_counter": false,
      "tipadas": [],
      "verbos": []
    },
    "table": "engagerise_campaigns"
  },
  {
    "chave": true,
    "expr": "attribute_not_exists(email)",
    "fn": "condicao",
    "id": "cond_key_put_not_exists",
    "names": null,
    "ok": true,
    "operacao": "put_item",
    "out": {
      "binds": [],
      "condicional": true,
      "cql": "IF NOT EXISTS",
      "em_attrs": [],
      "tabela_counter": false,
      "tipadas": [
        "email"
      ],
      "verbos": []
    },
    "table": "engagerise_users"
  },
  {
    "chave": true,
    "expr": "attribute_exists(email)",
    "fn": "condicao",
    "id": "cond_key_put_exists",
    "names": null,
    "ok": true,
    "operacao": "put_item",
    "out": {
      "binds": [],
      "condicional": true,
      "cql": "IF EXISTS",
      "em_attrs": [],
      "tabela_counter": false,
      "tipadas": [
        "email"
      ],
      "verbos": []
    },
    "table": "engagerise_users"
  },
  {
    "chave": true,
    "expr": "attribute_exists(email)",
    "fn": "condicao",
    "id": "cond_key_update_exists",
    "names": null,
    "ok": true,
    "operacao": "update_item",
    "out": {
      "binds": [],
      "condicional": true,
      "cql": "IF EXISTS",
      "em_attrs": [],
      "tabela_counter": false,
      "tipadas": [
        "email"
      ],
      "verbos": []
    },
    "table": "engagerise_users"
  },
  {
    "chave": false,
    "expr": "attribute_not_exists(email)",
    "fn": "condicao",
    "id": "cond_put_key_sem_flag_chave",
    "names": null,
    "ok": true,
    "operacao": "put_item",
    "out": {
      "binds": [],
      "condicional": true,
      "cql": "IF NOT EXISTS",
      "em_attrs": [],
      "tabela_counter": false,
      "tipadas": [
        "email"
      ],
      "verbos": []
    },
    "table": "engagerise_users"
  },
  {
    "chave": false,
    "code": "fora_de_escopo",
    "expr": "attribute_not_exists(#a) AND attribute_not_exists(#b)",
    "fn": "condicao",
    "id": "cond_and_recusa",
    "message": "fora_de_escopo: condicao composta",
    "names": {
      "#a": "status",
      "#b": "created_at"
    },
    "ok": false,
    "operacao": "update_item",
    "table": "engagerise_campaigns"
  },
  {
    "chave": false,
    "code": "fora_de_escopo",
    "expr": "or(#a = :x, #b = :y)",
    "fn": "condicao",
    "id": "cond_or_recusa",
    "message": "fora_de_escopo: or",
    "names": {
      "#a": "status",
      "#b": "created_at"
    },
    "ok": false,
    "operacao": "update_item",
    "table": "engagerise_campaigns"
  },
  {
    "chave": false,
    "code": "fora_de_escopo",
    "expr": "not(#a = :x)",
    "fn": "condicao",
    "id": "cond_not_recusa",
    "message": "fora_de_escopo: not",
    "names": {
      "#a": "status"
    },
    "ok": false,
    "operacao": "update_item",
    "table": "engagerise_campaigns"
  },
  {
    "chave": false,
    "code": "fora_de_escopo",
    "expr": "(#a = :x)",
    "fn": "condicao",
    "id": "cond_parenteses_recusa",
    "message": "fora_de_escopo: parenteses",
    "names": {
      "#a": "status"
    },
    "ok": false,
    "operacao": "update_item",
    "table": "engagerise_campaigns"
  },
  {
    "chave": false,
    "expr": "SET #st = :s, #ts = :u",
    "fn": "atualizacao",
    "id": "upd_set_simples",
    "names": {
      "#st": "status",
      "#ts": "updated_at"
    },
    "ok": true,
    "operacao": "update_item",
    "out": {
      "binds": [
        ":s",
        ":u"
      ],
      "condicional": false,
      "cql": "UPDATE engagerise_user_channels SET status = ?, updated_at = ?",
      "em_attrs": [],
      "tabela_counter": false,
      "tipadas": [
        "status",
        "updated_at"
      ],
      "verbos": [
        "SET"
      ]
    },
    "table": "engagerise_user_channels"
  },
  {
    "chave": false,
    "expr": "SET #v = #v + :n",
    "fn": "atualizacao",
    "id": "upd_incremento_plus",
    "names": {
      "#v": "value"
    },
    "ok": true,
    "operacao": "update_item",
    "out": {
      "binds": [
        ":n"
      ],
      "condicional": false,
      "cql": "UPDATE engagerise_counters SET value = value + ?",
      "em_attrs": [],
      "tabela_counter": false,
      "tipadas": [
        "value"
      ],
      "verbos": [
        "SET"
      ]
    },
    "table": "engagerise_counters"
  },
  {
    "chave": false,
    "expr": "SET #v = #v - :n",
    "fn": "atualizacao",
    "id": "upd_incremento_minus",
    "names": {
      "#v": "value"
    },
    "ok": true,
    "operacao": "update_item",
    "out": {
      "binds": [
        ":n"
      ],
      "condicional": false,
      "cql": "UPDATE engagerise_counters SET value = value - ?",
      "em_attrs": [],
      "tabela_counter": false,
      "tipadas": [
        "value"
      ],
      "verbos": [
        "SET"
      ]
    },
    "table": "engagerise_counters"
  },
  {
    "chave": false,
    "expr": "SET #st = if_not_exists(#st, :s)",
    "fn": "atualizacao",
    "id": "upd_if_not_exists",
    "names": {
      "#st": "status"
    },
    "ok": true,
    "operacao": "update_item",
    "out": {
      "binds": [
        ":s"
      ],
      "condicional": false,
      "cql": "UPDATE engagerise_campaigns SET status = ?",
      "em_attrs": [],
      "tabela_counter": false,
      "tipadas": [
        "status"
      ],
      "verbos": [
        "SET"
      ]
    },
    "table": "engagerise_campaigns"
  },
  {
    "chave": false,
    "expr": "REMOVE #a, #b",
    "fn": "atualizacao",
    "id": "upd_remove",
    "names": {
      "#a": "status",
      "#b": "created_at"
    },
    "ok": true,
    "operacao": "update_item",
    "out": {
      "binds": [],
      "condicional": false,
      "cql": "UPDATE engagerise_campaigns REMOVE status, created_at",
      "em_attrs": [],
      "tabela_counter": false,
      "tipadas": [
        "status",
        "created_at"
      ],
      "verbos": [
        "REMOVE"
      ]
    },
    "table": "engagerise_campaigns"
  },
  {
    "chave": false,
    "expr": "SET #st = :s REMOVE #c",
    "fn": "atualizacao",
    "id": "upd_set_remove",
    "names": {
      "#c": "created_at",
      "#st": "status"
    },
    "ok": true,
    "operacao": "update_item",
    "out": {
      "binds": [
        ":s"
      ],
      "condicional": false,
      "cql": "UPDATE engagerise_campaigns SET status = ? REMOVE created_at",
      "em_attrs": [],
      "tabela_counter": false,
      "tipadas": [
        "status",
        "created_at"
      ],
      "verbos": [
        "SET",
        "REMOVE"
      ]
    },
    "table": "engagerise_campaigns"
  },
  {
    "chave": false,
    "expr": "SET #name = :n, #st = :s",
    "fn": "atualizacao",
    "id": "upd_attrs_e_tipada",
    "names": {
      "#name": "name",
      "#st": "status"
    },
    "ok": true,
    "operacao": "update_item",
    "out": {
      "binds": [
        ":s"
      ],
      "condicional": false,
      "cql": "UPDATE engagerise_campaigns SET status = ?",
      "em_attrs": [
        "name"
      ],
      "tabela_counter": false,
      "tipadas": [
        "status"
      ],
      "verbos": [
        "SET"
      ]
    },
    "table": "engagerise_campaigns"
  },
  {
    "chave": false,
    "expr": "SET #name = :n",
    "fn": "atualizacao",
    "id": "upd_somente_attrs",
    "names": {
      "#name": "name"
    },
    "ok": true,
    "operacao": "update_item",
    "out": {
      "binds": [],
      "condicional": false,
      "cql": null,
      "em_attrs": [
        "name"
      ],
      "tabela_counter": false,
      "tipadas": [],
      "verbos": [
        "SET"
      ]
    },
    "table": "engagerise_campaigns"
  },
  {
    "chave": false,
    "expr": "REMOVE #name",
    "fn": "atualizacao",
    "id": "upd_remove_attrs",
    "names": {
      "#name": "name"
    },
    "ok": true,
    "operacao": "update_item",
    "out": {
      "binds": [],
      "condicional": false,
      "cql": null,
      "em_attrs": [
        "name"
      ],
      "tabela_counter": false,
      "tipadas": [],
      "verbos": [
        "REMOVE"
      ]
    },
    "table": "engagerise_campaigns"
  },
  {
    "chave": false,
    "expr": "ADD #v :n",
    "fn": "atualizacao",
    "id": "upd_add_counter",
    "names": {
      "#v": "value"
    },
    "ok": true,
    "operacao": "update_item",
    "out": {
      "binds": [
        ":n"
      ],
      "condicional": false,
      "cql": "UPDATE engagerise_counters SET value = value + ? WHERE counter_scope = ? AND counter_name = ?",
      "em_attrs": [],
      "tabela_counter": true,
      "tipadas": [
        "value"
      ],
      "verbos": [
        "ADD"
      ]
    },
    "table": "engagerise_counters"
  },
  {
    "chave": false,
    "code": "operador_invalido",
    "expr": "SET #l[0] = :v",
    "fn": "atualizacao",
    "id": "upd_list_index_recusa",
    "message": "operador_invalido: lexico em posicao 6",
    "names": {
      "#l": "items"
    },
    "ok": false,
    "operacao": "update_item",
    "table": "engagerise_campaigns"
  },
  {
    "chave": false,
    "code": "operador_invalido",
    "expr": "SET #m.#f = :v",
    "fn": "atualizacao",
    "id": "upd_nested_path_recusa",
    "message": "operador_invalido: lexico em posicao 6",
    "names": {
      "#f": "field",
      "#m": "meta"
    },
    "ok": false,
    "operacao": "update_item",
    "table": "engagerise_campaigns"
  },
  {
    "chave": false,
    "code": "names_incompleto",
    "expr": "#pk = :pk",
    "fn": "chave",
    "id": "err_names_incompleto",
    "message": "names_incompleto: #pk",
    "names": null,
    "ok": false,
    "operacao": "update_item",
    "table": "engagerise_users"
  },
  {
    "chave": false,
    "code": "operador_invalido",
    "expr": "#pk < :pk",
    "fn": "chave",
    "id": "err_operador_invalido",
    "message": "operador_invalido: particao exige igualdade",
    "names": {
      "#pk": "email"
    },
    "ok": false,
    "operacao": "update_item",
    "table": "engagerise_users"
  },
  {
    "chave": false,
    "code": "allow_filtering_necessario",
    "expr": "#x = :v",
    "fn": "chave",
    "id": "err_allow_filtering",
    "message": "allow_filtering_necessario: story_url",
    "names": {
      "#x": "story_url"
    },
    "ok": false,
    "operacao": "update_item",
    "table": "engagerise_campaign_mentions"
  },
  {
    "chave": false,
    "code": "clustering_descontinuo",
    "expr": "#pk = :pk AND #c2 = :b",
    "fn": "chave",
    "id": "err_clustering_descontinuo",
    "message": "clustering_descontinuo: content_sk",
    "names": {
      "#c2": "content_sk",
      "#pk": "status"
    },
    "ok": false,
    "operacao": "update_item",
    "table": "engagerise_content_by_status"
  },
  {
    "chave": false,
    "code": "lwt_em_counter",
    "expr": "attribute_not_exists(#cs)",
    "fn": "condicao",
    "id": "err_lwt_counter",
    "message": "lwt_em_counter: LWT nao coexiste com counter",
    "names": {
      "#cs": "counter_scope"
    },
    "ok": false,
    "operacao": "update_item",
    "table": "engagerise_counters"
  },
  {
    "chave": false,
    "code": "add_misturado",
    "expr": "SET default_message=:m, updated_at=:u ADD realtime_config_version :one",
    "fn": "atualizacao",
    "id": "err_add_misturado",
    "message": "add_misturado: ADD exige expressao sozinha",
    "names": null,
    "ok": false,
    "operacao": "update_item",
    "table": "engagerise_campaigns"
  },
  {
    "chave": false,
    "code": "add_fora_de_counter",
    "expr": "ADD #v :n",
    "fn": "atualizacao",
    "id": "err_add_fora_counter",
    "message": "add_fora_de_counter: engagerise_campaigns",
    "names": {
      "#v": "value"
    },
    "ok": false,
    "operacao": "update_item",
    "table": "engagerise_campaigns"
  },
  {
    "chave": false,
    "code": "tabela_desconhecida",
    "expr": "SET #a = :v",
    "fn": "atualizacao",
    "id": "err_tabela_desconhecida",
    "message": "tabela_desconhecida: tabela_inexistente",
    "names": {
      "#a": "x"
    },
    "ok": false,
    "operacao": "update_item",
    "table": "tabela_inexistente"
  },
  {
    "chave": false,
    "code": "fora_de_escopo",
    "expr": "DELETE #s :v",
    "fn": "atualizacao",
    "id": "err_fora_delete",
    "message": "fora_de_escopo: DELETE",
    "names": {
      "#s": "status"
    },
    "ok": false,
    "operacao": "update_item",
    "table": "engagerise_campaigns"
  },
  {
    "chave": false,
    "code": "fora_de_escopo",
    "expr": "contains(#st, :s)",
    "fn": "condicao",
    "id": "err_fora_contains",
    "message": "fora_de_escopo: contains",
    "names": {
      "#st": "status"
    },
    "ok": false,
    "operacao": "update_item",
    "table": "engagerise_campaigns"
  },
  {
    "chave": false,
    "code": "fora_de_escopo",
    "expr": "begins_with(#st, :s)",
    "fn": "condicao",
    "id": "err_fora_begins_cond",
    "message": "fora_de_escopo: begins_with",
    "names": {
      "#st": "status"
    },
    "ok": false,
    "operacao": "update_item",
    "table": "engagerise_campaigns"
  },
  {
    "chave": false,
    "code": "fora_de_escopo",
    "expr": "size(#a) = :n",
    "fn": "condicao",
    "id": "err_fora_size",
    "message": "fora_de_escopo: size",
    "names": {
      "#a": "status"
    },
    "ok": false,
    "operacao": "update_item",
    "table": "engagerise_campaigns"
  },
  {
    "chave": false,
    "code": "fora_de_escopo",
    "expr": "attribute_type(#a, :t)",
    "fn": "condicao",
    "id": "err_fora_attribute_type",
    "message": "fora_de_escopo: attribute_type",
    "names": {
      "#a": "status"
    },
    "ok": false,
    "operacao": "update_item",
    "table": "engagerise_campaigns"
  },
  {
    "chave": true,
    "code": "fora_de_escopo",
    "expr": "attribute_not_exists(email)",
    "fn": "condicao",
    "id": "err_chave_update_not_exists",
    "message": "fora_de_escopo: chave: apenas attribute_exists/not_exists",
    "names": null,
    "ok": false,
    "operacao": "update_item",
    "table": "engagerise_users"
  },
  {
    "chave": false,
    "code": "operador_invalido",
    "expr": "attribute_not_exists(#pk)",
    "fn": "condicao",
    "id": "err_cond_operacao_invalida",
    "message": "operador_invalido: delete_item",
    "names": {
      "#pk": "email"
    },
    "ok": false,
    "operacao": "delete_item",
    "table": "engagerise_users"
  },
  {
    "chave": false,
    "code": "operador_invalido",
    "expr": "attribute_not_exists(#pk",
    "fn": "condicao",
    "id": "err_cond_malformada",
    "message": "operador_invalido: attribute_not_exists mal formada",
    "names": {
      "#pk": "email"
    },
    "ok": false,
    "operacao": "update_item",
    "table": "engagerise_users"
  },
  {
    "chave": false,
    "code": "operador_invalido",
    "expr": "ADD #v :n",
    "fn": "atualizacao",
    "id": "err_add_nao_value",
    "message": "operador_invalido: ADD em counter so sobre value",
    "names": {
      "#v": "counter_scope"
    },
    "ok": false,
    "operacao": "update_item",
    "table": "engagerise_counters"
  }
]
`
