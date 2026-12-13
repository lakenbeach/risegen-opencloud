package cql

// Testes offline do TableSchema: TypedColumns/SortedColumnNames. A descoberta
// live em system_schema.columns (incluindo falha alta multi-clustering e
// identificador_invalido) esta coberta em tableops_test.go — mesmo pacote,
// mesma suite.

import (
	"reflect"
	"testing"
)

func TestTypedColumnsExcluiAttrs(t *testing.T) {
	schema := testSchema()
	typed := schema.TypedColumns()
	if _, ok := typed["attrs"]; ok {
		t.Errorf("attrs nao e coluna tipada: %v", typed)
	}
	want := map[string]string{"pk": "text", "sk": "text", "created_at": "timestamp"}
	if !reflect.DeepEqual(typed, want) {
		t.Errorf("TypedColumns: obtido %v, esperado %v", typed, want)
	}
}

func TestSortedColumnNamesDeterministico(t *testing.T) {
	schema := testSchema()
	got := schema.SortedColumnNames()
	want := []string{"attrs", "created_at", "pk", "sk"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("SortedColumnNames: obtido %v, esperado %v", got, want)
	}
}
