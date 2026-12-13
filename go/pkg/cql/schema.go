package cql

// Descoberta de schema em system_schema.columns, espelhando o que a fachada
// Python sabe pelo DDL congelado: 1 partition key, 0 ou 1 clustering key e as
// colunas regulares com seus tipos CQL. O modelo do bridge e 1PK+1SK —
// tabelas com chave composta falham alto na abertura.

import (
	"errors"
	"fmt"
	"regexp"
	"sort"

	"github.com/gocql/gocql"
)

// ErrIdentificadorInvalido e retornado quando um nome de keyspace/tabela nao
// casa ^[a-z][a-z0-9_]*$ — defesa contra CQL injection via nome de tabela.
// A mensagem carrega o codigo estavel identificador_invalido.
var ErrIdentificadorInvalido = errors.New("identificador_invalido")

// ErrChaveComposta e retornado quando a tabela tem mais de 1 coluna de
// partition key ou mais de 1 coluna de clustering — fora do modelo 1PK+1SK
// do bridge.
var ErrChaveComposta = errors.New("chave_composta_nao_suportada")

// ErrTabelaNaoEncontrada e retornado quando system_schema.columns nao tem
// linhas para o par keyspace/tabela.
var ErrTabelaNaoEncontrada = errors.New("tabela_nao_encontrada")

var reIdentificador = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)

// ValidarIdentificador rejeita nomes fora de ^[a-z][a-z0-9_]*$. Os
// identificadores do DDL engagerise sao lowercase snake seguros; qualquer
// outra coisa e recusada em vez de quoted — nunca concatenada no CQL.
func ValidarIdentificador(nome string) error {
	if !reIdentificador.MatchString(nome) {
		return fmt.Errorf("%w: %q", ErrIdentificadorInvalido, nome)
	}
	return nil
}

// ColumnMeta descreve uma coluna descoberta em system_schema.columns.
type ColumnMeta struct {
	Name     string
	Type     string // tipo CQL como declarado (ex.: "text", "timestamp")
	Kind     string // partition_key | clustering | regular | static
	Position int
}

// TableSchema e o schema descoberto de uma tabela no modelo 1PK+1SK.
type TableSchema struct {
	Keyspace string
	Table    string
	// PartitionKey e a unica coluna de partition key.
	PartitionKey ColumnMeta
	// ClusteringKey e a unica coluna de clustering; HasClustering false
	// quando a tabela nao tem clustering.
	ClusteringKey ColumnMeta
	HasClustering bool
	// Columns mapeia nome -> tipo CQL para TODAS as colunas (chaves,
	// regulares e estaticas), inclusive attrs.
	Columns map[string]string
}

// TypedColumns devolve o conjunto de colunas tipadas — todas exceto attrs —
// na forma nome -> tipo, que e o que particiona blob vs coluna nativa no
// encode (encode_item do Python: typed = colunas declaradas menos attrs).
func (s *TableSchema) TypedColumns() map[string]string {
	out := make(map[string]string, len(s.Columns))
	for name, typ := range s.Columns {
		if name == "attrs" {
			continue
		}
		out[name] = typ
	}
	return out
}

// SortedColumnNames devolve os nomes de coluna ordenados — ordem
// deterministica para construir INSERT/SELECT reproduziveis em teste.
func (s *TableSchema) SortedColumnNames() []string {
	names := make([]string, 0, len(s.Columns))
	for name := range s.Columns {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// DiscoverSchema le system_schema.columns para keyspace/table e monta o
// TableSchema. Falha alta (error, nunca silent) quando a tabela tem mais de
// 1 coluna de partition key ou mais de 1 de clustering — as 5 tabelas
// multi-clustering do DDL nunca passam por este caminho.
func DiscoverSchema(sess *gocql.Session, keyspace, table string) (*TableSchema, error) {
	if err := ValidarIdentificador(keyspace); err != nil {
		return nil, err
	}
	if err := ValidarIdentificador(table); err != nil {
		return nil, err
	}

	iter := sess.Query(
		`SELECT column_name, kind, position, type FROM system_schema.columns
		 WHERE keyspace_name = ? AND table_name = ?`,
		keyspace, table,
	).Iter()

	var metas []ColumnMeta
	var name, kind, typ string
	var position int
	for iter.Scan(&name, &kind, &position, &typ) {
		metas = append(metas, ColumnMeta{Name: name, Type: typ, Kind: kind, Position: position})
	}
	if err := iter.Close(); err != nil {
		return nil, fmt.Errorf("descoberta de schema em %s.%s: %w", keyspace, table, err)
	}
	if len(metas) == 0 {
		return nil, fmt.Errorf("%w: %s.%s", ErrTabelaNaoEncontrada, keyspace, table)
	}

	schema := &TableSchema{
		Keyspace: keyspace,
		Table:    table,
		Columns:  make(map[string]string, len(metas)),
	}
	var partitions, clusterings []ColumnMeta
	for _, m := range metas {
		schema.Columns[m.Name] = m.Type
		switch m.Kind {
		case "partition_key":
			partitions = append(partitions, m)
		case "clustering":
			clusterings = append(clusterings, m)
		}
	}
	if len(partitions) != 1 {
		return nil, fmt.Errorf("%w: %s.%s tem %d colunas de partition key (modelo 1PK+1SK)",
			ErrChaveComposta, keyspace, table, len(partitions))
	}
	if len(clusterings) > 1 {
		return nil, fmt.Errorf("%w: %s.%s tem %d colunas de clustering (modelo 1PK+1SK)",
			ErrChaveComposta, keyspace, table, len(clusterings))
	}
	schema.PartitionKey = partitions[0]
	if len(clusterings) == 1 {
		schema.ClusteringKey = clusterings[0]
		schema.HasClustering = true
	}
	return schema, nil
}
