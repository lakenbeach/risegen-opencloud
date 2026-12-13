package cql

// Testes da introspecção de schema/TTL. O teste live usa keyspace exclusivo
// engagerise_t038c_introspect, criado e dropado pelo próprio teste.

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/gocql/gocql"
)

func setupSchemaIntrospectionKeyspace(t *testing.T) *gocql.Session {
	t.Helper()
	cfg := NewClusterConfig([]string{"127.0.0.1"}, "system", 19042, 10*time.Second)
	sys, err := OpenSession(cfg)
	if err != nil {
		t.Fatalf("OpenSession system: %v", err)
	}
	if err := sys.Query(`CREATE KEYSPACE IF NOT EXISTS engagerise_t038c_introspect
		WITH replication = {'class': 'SimpleStrategy', 'replication_factor': 1}`).Exec(); err != nil {
		sys.Close()
		t.Fatalf("CREATE KEYSPACE: %v", err)
	}
	if err := sys.Query(`CREATE TABLE IF NOT EXISTS engagerise_t038c_introspect.engagerise_comment_replies (
		post_id text,
		comment_id text,
		expires_at timestamp,
		attrs text,
		PRIMARY KEY ((post_id), comment_id)
	)`).Exec(); err != nil {
		sys.Close()
		t.Fatalf("CREATE TABLE: %v", err)
	}
	t.Cleanup(func() {
		if err := sys.Query("DROP KEYSPACE IF EXISTS engagerise_t038c_introspect").Exec(); err != nil {
			t.Errorf("DROP KEYSPACE: %v", err)
		}
		sys.Close()
	})

	cfg = NewClusterConfig([]string{"127.0.0.1"}, "engagerise_t038c_introspect", 19042, 10*time.Second)
	sess, err := OpenSession(cfg)
	if err != nil {
		t.Fatalf("OpenSession keyspace: %v", err)
	}
	t.Cleanup(sess.Close)
	return sess
}

func TestContractTableByName(t *testing.T) {
	contract, err := ContractTableByName("engagerise_campaign_posts")
	if err != nil {
		t.Fatalf("ContractTableByName: %v", err)
	}
	if len(contract.Partition) != 1 || contract.Partition[0] != "campaign_id" {
		t.Errorf("partition diverge: %#v", contract.Partition)
	}
	if len(contract.Clustering) != 1 || contract.Clustering[0] != "post_id" {
		t.Errorf("clustering diverge: %#v", contract.Clustering)
	}

	_, err = ContractTableByName("engagerise_inexistente")
	if !errors.Is(err, ErrTabelaDesconhecida) || !strings.Contains(err.Error(), "tabela_desconhecida") {
		t.Errorf("esperado ErrTabelaDesconhecida estável, obtido %v", err)
	}
	_, err = ContractTableByName("x'; DROP TABLE")
	if !errors.Is(err, ErrIdentificadorInvalido) {
		t.Errorf("identificador malicioso: esperado ErrIdentificadorInvalido, obtido %v", err)
	}
}

func TestInspectAndSetDefaultTTLLive(t *testing.T) {
	sess := setupSchemaIntrospectionKeyspace(t)

	physical, err := InspectSystemTable(sess, "engagerise_t038c_introspect", "engagerise_comment_replies")
	if err != nil {
		t.Fatalf("InspectSystemTable: %v", err)
	}
	if physical.DefaultTTL != 0 {
		t.Fatalf("default inicial deveria ser 0, obtido %d", physical.DefaultTTL)
	}
	if physical.Columns["post_id"] != "text" || physical.Columns["expires_at"] != "timestamp" {
		t.Errorf("colunas físicas divergem: %#v", physical.Columns)
	}

	if err := SetDefaultTTL(sess, "engagerise_t038c_introspect", "engagerise_comment_replies", 123); err != nil {
		t.Fatalf("SetDefaultTTL(123): %v", err)
	}
	got, err := DefaultTTL(sess, "engagerise_t038c_introspect", "engagerise_comment_replies")
	if err != nil {
		t.Fatalf("DefaultTTL: %v", err)
	}
	if got != 123 {
		t.Errorf("default_time_to_live obtido %d, esperado 123", got)
	}
	if err := SetDefaultTTL(sess, "engagerise_t038c_introspect", "engagerise_comment_replies", -1); !errors.Is(err, ErrTTLInvalido) {
		t.Errorf("TTL negativo: esperado ErrTTLInvalido, obtido %v", err)
	}
}
