package adapter

// Caminho CQL dos 7 exports genericos (US7/T037c): funcoes paralelas as de
// database.go, com o despacho nos exports de main.go (handle.Session != nil
// seleciona este path). As funcoes docstore ficam intactas — ver o relatorio
// da fatia para a justificativa de churn.
//
// O filtro client-side de Query/Scan REUSA matchesFilters de database.go —
// o mesmo criterio do path docstore, aplicado apos o fetch, como na fachada
// Python de producao.

import (
	"context"
	"errors"

	"github.com/lakenbeach/risegen-opencloud/go/pkg/cql"
)

func requireCQL(handle *TableHandle) error {
	if handle == nil || handle.Session == nil || handle.Schema == nil {
		return &DatabaseError{Code: "INVALID_CONFIG", Message: "table handle has no CQL session"}
	}
	return nil
}

func classifyCQLError(operation string, err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, cql.ErrNaoEncontrado) {
		return &DatabaseError{Code: "NOT_FOUND", Message: "item not found", Err: err}
	}
	if errors.Is(err, cql.ErrSemPartitionKey) {
		return &DatabaseError{Code: "INVALID_CONFIG", Message: err.Error(), Err: err}
	}
	if errors.Is(err, cql.ErrIdentificadorInvalido) {
		return &DatabaseError{Code: "INVALID_CONFIG", Message: err.Error(), Err: err}
	}
	return &DatabaseError{
		Code:    "UNKNOWN",
		Message: "operation " + operation + " failed",
		Err:     err,
	}
}

func toCQLFilters(filters []QueryFilter) []cql.Filter {
	out := make([]cql.Filter, len(filters))
	for i, f := range filters {
		out[i] = cql.Filter{Field: f.Field, Operator: f.Operator, Value: f.Value}
	}
	return out
}

// PutItemCQL inserts or replaces the whole item via a full CQL INSERT.
func PutItemCQL(ctx context.Context, handle *TableHandle, item Item) error {
	if err := requireCQL(handle); err != nil {
		return err
	}
	if len(item) == 0 {
		return &DatabaseError{Code: "INVALID_CONFIG", Message: "item cannot be empty"}
	}
	if err := cql.PutItemCQL(ctx, handle.Session, handle.Schema, item); err != nil {
		return classifyCQLError("PUT_ITEM", err)
	}
	return nil
}

// GetItemByKeyCQL retrieves the item by its full key (partition + clustering).
func GetItemByKeyCQL(ctx context.Context, handle *TableHandle, keys Item) (Item, error) {
	if err := requireCQL(handle); err != nil {
		return nil, err
	}
	if len(keys) == 0 {
		return nil, &DatabaseError{Code: "INVALID_CONFIG", Message: "key fields are required"}
	}
	item, err := cql.GetItemCQL(ctx, handle.Session, handle.Schema, keys)
	if err != nil {
		return nil, classifyCQLError("GET_ITEM", err)
	}
	return Item(item), nil
}

// DeleteItemByKeyCQL removes the item identified by its full key.
func DeleteItemByKeyCQL(ctx context.Context, handle *TableHandle, keys Item) error {
	if err := requireCQL(handle); err != nil {
		return err
	}
	if len(keys) == 0 {
		return &DatabaseError{Code: "INVALID_CONFIG", Message: "key fields are required"}
	}
	if err := cql.DeleteItemCQL(ctx, handle.Session, handle.Schema, keys); err != nil {
		return classifyCQLError("DELETE_ITEM", err)
	}
	return nil
}

// UpdateItemByKeyCQL merges updates into the item: mandatory read-before-write
// inside cql.UpdateItemCQL, never a partial UPDATE of the attrs blob.
func UpdateItemByKeyCQL(ctx context.Context, handle *TableHandle, keys Item, updates Item) error {
	if err := requireCQL(handle); err != nil {
		return err
	}
	if len(keys) == 0 {
		return &DatabaseError{Code: "INVALID_CONFIG", Message: "key fields are required"}
	}
	if err := cql.UpdateItemCQL(ctx, handle.Session, handle.Schema, keys, updates); err != nil {
		return classifyCQLError("UPDATE_ITEM", err)
	}
	return nil
}

// QueryCQL executes a query scoped to the partition key equality. The
// equality is mandatory — its absence is the stable error
// query_sem_partition_key. Clustering predicates (=, <, <=, >, >=) push down
// into the SELECT; every filter is then re-evaluated client-side with the
// same matchesFilters criterion as the docstore path, after the fetch.
func QueryCQL(ctx context.Context, handle *TableHandle, filters []QueryFilter) (*QueryResult, error) {
	if err := requireCQL(handle); err != nil {
		return nil, err
	}
	cqlFilters := toCQLFilters(filters)
	if _, err := cql.PartitionKeyFilter(handle.Schema, cqlFilters); err != nil {
		return nil, classifyCQLError("QUERY", err)
	}
	rows, err := cql.SelectRows(ctx, handle.Session, handle.Schema, cqlFilters)
	if err != nil {
		return nil, classifyCQLError("QUERY", err)
	}
	items := []Item{}
	for _, row := range rows {
		item := Item(row)
		if matchesFilters(item, filters) {
			items = append(items, item)
		}
	}
	return &QueryResult{Items: items, Count: len(items)}, nil
}

// ScanCQL performs a full table scan: SELECT without key restriction plus
// client-side filters — the same semantics as the docstore scan today.
func ScanCQL(ctx context.Context, handle *TableHandle, filters []QueryFilter) (*QueryResult, error) {
	if err := requireCQL(handle); err != nil {
		return nil, err
	}
	rows, err := cql.SelectRows(ctx, handle.Session, handle.Schema, nil)
	if err != nil {
		return nil, classifyCQLError("SCAN", err)
	}
	items := []Item{}
	for _, row := range rows {
		item := Item(row)
		if len(filters) == 0 || matchesFilters(item, filters) {
			items = append(items, item)
		}
	}
	return &QueryResult{Items: items, Count: len(items)}, nil
}
