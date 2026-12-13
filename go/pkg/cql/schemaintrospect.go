package cql

// Introspecção de schema para o caminho CQL de diagnóstico (spec 009, T038c).
// O contrato DDL versionado (ddlmap.go) decide QUAIS tabelas existem no
// contrato; system_schema responde se a tabela física existe no keyspace e qual
// é o default_time_to_live efetivo. Nenhuma função aqui cria, altera colunas ou
// apaga tabela — a única DDL emitida é o ALTER de default_time_to_live.

import (
	"errors"
	"fmt"
	"time"

	"github.com/gocql/gocql"
)

// ErrTabelaDesconhecida é retornado quando o nome não consta do contrato DDL
// versionado. A mensagem carrega o código estável tabela_desconhecida.
var ErrTabelaDesconhecida = errors.New("tabela_desconhecida")

// ErrTTLInvalido é retornado para um default_time_to_live negativo.
var ErrTTLInvalido = errors.New("ttl_invalido")

// ContractTable expõe a forma de chave/colunas do contrato DDL versionado sem
// vazar o tipo interno gerado em ddlmap.go.
type ContractTable struct {
	Columns    []string
	Partition  []string
	Clustering []string
}

func copyStrings(in []string) []string {
	out := make([]string, len(in))
	copy(out, in)
	return out
}

// ContractTableByName devolve a entrada do contrato DDL versionado. Um nome
// fora do contrato é recusado com ErrTabelaDesconhecida; um identificador
// malformado continua sendo identificador_invalido.
func ContractTableByName(table string) (ContractTable, error) {
	if err := ValidarIdentificador(table); err != nil {
		return ContractTable{}, err
	}
	entry, ok := ddlCongelado[table]
	if !ok {
		return ContractTable{}, fmt.Errorf("%w: %s", ErrTabelaDesconhecida, table)
	}
	return ContractTable{
		Columns:    copyStrings(entry.Columns),
		Partition:  copyStrings(entry.Partition),
		Clustering: copyStrings(entry.Clustering),
	}, nil
}

// SystemTableSchema é a introspecção física mínima da tabela no keyspace.
type SystemTableSchema struct {
	DefaultTTL int
	Columns    map[string]string
}

// InspectSystemTable lê system_schema.tables e system_schema.columns. Na
// versão medida do Cassandra, default_time_to_live é coluna direta de
// system_schema.tables (não um mapa options); a leitura é feita nessa forma.
func InspectSystemTable(sess *gocql.Session, keyspace, table string) (*SystemTableSchema, error) {
	if err := ValidarIdentificador(keyspace); err != nil {
		return nil, err
	}
	if err := ValidarIdentificador(table); err != nil {
		return nil, err
	}

	var defaultTTL int
	err := sess.Query(
		`SELECT default_time_to_live FROM system_schema.tables
		 WHERE keyspace_name = ? AND table_name = ?`,
		keyspace, table,
	).Scan(&defaultTTL)
	if errors.Is(err, gocql.ErrNotFound) {
		return nil, fmt.Errorf("%w: %s.%s", ErrTabelaNaoEncontrada, keyspace, table)
	}
	if err != nil {
		return nil, fmt.Errorf("leitura de system_schema.tables em %s.%s: %w", keyspace, table, err)
	}

	iter := sess.Query(
		`SELECT column_name, type FROM system_schema.columns
		 WHERE keyspace_name = ? AND table_name = ?`,
		keyspace, table,
	).Iter()
	columns := map[string]string{}
	var name, typ string
	for iter.Scan(&name, &typ) {
		columns[name] = typ
	}
	if err := iter.Close(); err != nil {
		return nil, fmt.Errorf("leitura de system_schema.columns em %s.%s: %w", keyspace, table, err)
	}
	if len(columns) == 0 {
		return nil, fmt.Errorf("%w: %s.%s", ErrTabelaNaoEncontrada, keyspace, table)
	}
	return &SystemTableSchema{DefaultTTL: defaultTTL, Columns: columns}, nil
}

// DefaultTTL lê somente o default_time_to_live físico da tabela.
func DefaultTTL(sess *gocql.Session, keyspace, table string) (int, error) {
	schema, err := InspectSystemTable(sess, keyspace, table)
	if err != nil {
		return 0, err
	}
	return schema.DefaultTTL, nil
}

// SetDefaultTTL executa ALTER TABLE ... WITH default_time_to_live = seconds e
// verifica o valor efetivo relendo system_schema.tables. A verificação faz um
// poll curto porque a propagação de schema é visível após o schema agreement.
func SetDefaultTTL(sess *gocql.Session, keyspace, table string, seconds int) error {
	if seconds < 0 {
		return fmt.Errorf("%w: %d", ErrTTLInvalido, seconds)
	}
	if err := ValidarIdentificador(keyspace); err != nil {
		return err
	}
	if err := ValidarIdentificador(table); err != nil {
		return err
	}

	stmt := fmt.Sprintf("ALTER TABLE %s.%s WITH default_time_to_live = %d", keyspace, table, seconds)
	if err := sess.Query(stmt).Exec(); err != nil {
		return fmt.Errorf("alter default_time_to_live em %s.%s: %w", keyspace, table, err)
	}

	var lastErr error
	for attempt := 0; attempt < 50; attempt++ {
		got, err := DefaultTTL(sess, keyspace, table)
		if err == nil && got == seconds {
			return nil
		}
		if err != nil {
			lastErr = err
		} else {
			lastErr = fmt.Errorf("default_time_to_live verificado=%d esperado=%d", got, seconds)
		}
		time.Sleep(100 * time.Millisecond)
	}
	return fmt.Errorf("verificação de default_time_to_live em %s.%s: %w", keyspace, table, lastErr)
}
