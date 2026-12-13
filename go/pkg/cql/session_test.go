package cql

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/gocql/gocql"
)

// requireEngageriseContractSchema declara a dependencia ambiental dos testes
// que leem o keyspace de contrato completo. O keyspace nao nasce do repo
// publico; onde ele nao foi provisionado, o skip e a resposta honesta.
func requireEngageriseContractSchema(t *testing.T) {
	t.Helper()
	cfg := NewClusterConfig([]string{"127.0.0.1"}, "system", 19042, 10*time.Second)
	sess, err := OpenSession(cfg)
	if err != nil {
		t.Fatalf("OpenSession system: %v", err)
	}
	defer sess.Close()
	var count int
	if err := sess.Query("SELECT COUNT(*) FROM system_schema.keyspaces WHERE keyspace_name='engagerise'").Scan(&count); err != nil {
		t.Fatalf("COUNT de system_schema.keyspaces: %v", err)
	}
	if count == 0 {
		t.Skip("engagerise contract schema not provisioned")
	}
}

// Teste de ponta a ponta contra o Cassandra local (porta 19042, keyspace
// engagerise). Contador nomeado: 51 tabelas e 10 índices SAI no keyspace
// engagerise, medidos no DDL congelado (contracts/cql-schema.cql) e no
// cluster vivo. O teste exige o keyspace de contrato provisionado; sem ele,
// declara skip em vez de fingir uma dependencia inexistente.
func TestOpenSessionLive(t *testing.T) {
	requireEngageriseContractSchema(t)
	cfg := NewClusterConfig([]string{"127.0.0.1"}, "engagerise", 19042, 10*time.Second)
	sess, err := OpenSession(cfg)
	if err != nil {
		t.Fatalf("OpenSession: %v", err)
	}
	defer sess.Close()
	if sess == nil {
		t.Fatal("OpenSession devolveu sessão nil")
	}

	// (a) Controle: uma query real responde.
	var releaseVersion string
	if err := sess.Query("SELECT release_version FROM system.local").Scan(&releaseVersion); err != nil {
		t.Fatalf("query de controle em system.local: %v", err)
	}
	if releaseVersion == "" {
		t.Fatal("system.local.release_version veio vazio")
	}

	// (b) Contador: 51 tabelas e 10 índices no keyspace engagerise.
	var tables, indexes int
	if err := sess.Query("SELECT COUNT(*) FROM system_schema.tables WHERE keyspace_name='engagerise'").Scan(&tables); err != nil {
		t.Fatalf("COUNT de system_schema.tables: %v", err)
	}
	if err := sess.Query("SELECT COUNT(*) FROM system_schema.indexes WHERE keyspace_name='engagerise'").Scan(&indexes); err != nil {
		t.Fatalf("COUNT de system_schema.indexes: %v", err)
	}
	if tables != 51 {
		t.Errorf("tabelas no keyspace engagerise: obtido %d, esperado 51", tables)
	}
	if indexes != 10 {
		t.Errorf("índices no keyspace engagerise: obtido %d, esperado 10", indexes)
	}

	// (c) Defaults de configurar_sessao aplicados pela OpenSession.
	if cfg.Consistency != gocql.LocalOne {
		t.Errorf("cfg.Consistency: obtido %v, esperado LocalOne", cfg.Consistency)
	}
	if cfg.SerialConsistency != gocql.LocalSerial {
		t.Errorf("cfg.SerialConsistency: obtido %v, esperado LocalSerial", cfg.SerialConsistency)
	}
	if cfg.ProtoVersion != 4 {
		t.Errorf("cfg.ProtoVersion: obtido %d, esperado 4", cfg.ProtoVersion)
	}
}

func TestConsistenciaPara(t *testing.T) {
	cases := []struct {
		operacao string
		want     gocql.Consistency
		wantErr  bool
	}{
		{"escrita", gocql.LocalOne, false},
		{"leitura", gocql.LocalOne, false},
		{"leitura_condicional", gocql.LocalQuorum, false},
		{"lwt", gocql.Any, true},
		{"desconhecida", gocql.Any, true},
	}
	for _, tc := range cases {
		got, err := ConsistenciaPara(tc.operacao)
		if tc.wantErr {
			if !errors.Is(err, ErrOperacaoDesconhecida) {
				t.Errorf("ConsistenciaPara(%q): esperado ErrOperacaoDesconhecida, obtido %v", tc.operacao, err)
			}
			continue
		}
		if err != nil {
			t.Errorf("ConsistenciaPara(%q): erro inesperado %v", tc.operacao, err)
			continue
		}
		if got != tc.want {
			t.Errorf("ConsistenciaPara(%q): obtido %v, esperado %v", tc.operacao, got, tc.want)
		}
	}
}

func TestConsistenciaSerialPara(t *testing.T) {
	got, err := ConsistenciaSerialPara("lwt")
	if err != nil {
		t.Fatalf("ConsistenciaSerialPara(lwt): erro inesperado %v", err)
	}
	if got != gocql.LocalSerial {
		t.Errorf("ConsistenciaSerialPara(lwt): obtido %v, esperado LocalSerial", got)
	}
	for _, operacao := range []string{"escrita", "leitura", "leitura_condicional", "desconhecida"} {
		if _, err := ConsistenciaSerialPara(operacao); !errors.Is(err, ErrOperacaoDesconhecida) {
			t.Errorf("ConsistenciaSerialPara(%q): esperado ErrOperacaoDesconhecida, obtido %v", operacao, err)
		}
	}
}

func TestErrOperacaoDesconhecidaCodigoEstavel(t *testing.T) {
	if _, err := ConsistenciaPara("x"); err == nil || !strings.Contains(err.Error(), "operacao_desconhecida") {
		t.Errorf("mensagem de erro deve conter o código estável operacao_desconhecida, obtido %v", err)
	}
	if _, err := ConsistenciaSerialPara("x"); err == nil || !strings.Contains(err.Error(), "operacao_desconhecida") {
		t.Errorf("mensagem de erro deve conter o código estável operacao_desconhecida, obtido %v", err)
	}
}
