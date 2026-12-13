package adapter

// Despacho/adaptacao de envelope dos 4 exports nativos para o path CQL
// (spec 009, T038b). O envelope externo e o mesmo de dynamo_native.go:
// campos JSON em string, ExpressionAttributeNames/Values como objetos JSON
// serializados, resposta com items/count/last_evaluated_key ou item.
//
// Contrato consumido pelo binding Python NativeDynamoTable:
//   - query: result["items"] lista de objetos plain, result["count"] int e
//     result["last_evaluated_key"] opcional contendo somente as chaves;
//   - update/delete: result["item"] vira {"Attributes": ...} quando presente;
//   - put: sucesso nao carrega dados.
// O path CQL adiciona scanned_count (boto3 ScannedCount) de forma aditiva; o
// binding atual ignora campos desconhecidos, entao o contrato existente nao
// muda. Erros condicionais carregam o code estavel
// ConditionalCheckFailedException, o mesmo code do ClientError da fachada.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/lakenbeach/risegen-opencloud/go/pkg/cql"
)

// NativeQueryCQLResult e a forma de adapter do resultado CQL: items usa o
// tipo Item do envelope e ScannedCount acompanha Count como no boto3.
type NativeQueryCQLResult struct {
	Items            []Item
	LastEvaluatedKey map[string]interface{}
	Count            int
	ScannedCount     int
}

func decodeMapPreserveNumbers(raw, field string) (map[string]interface{}, error) {
	if strings.TrimSpace(raw) == "" {
		return nil, nil
	}
	var out map[string]interface{}
	dec := json.NewDecoder(strings.NewReader(raw))
	dec.UseNumber()
	if err := dec.Decode(&out); err != nil {
		return nil, &DatabaseError{Code: "invalid_input", Message: fmt.Sprintf("invalid %s JSON: %v", field, err)}
	}
	return out, nil
}

func decodeExpressionNames(raw string) (map[string]string, error) {
	generic, err := decodeMapPreserveNumbers(raw, "expression_names")
	if err != nil || generic == nil {
		return nil, err
	}
	out := make(map[string]string, len(generic))
	for k, v := range generic {
		s, ok := v.(string)
		if !ok {
			return nil, &DatabaseError{Code: "invalid_input", Message: "expression_names values must be strings"}
		}
		out[k] = s
	}
	return out, nil
}

func decodeExpressionValues(raw string) (map[string]interface{}, error) {
	return decodeMapPreserveNumbers(raw, "expression_values")
}

func classifyNativeCQLError(operation string, err error) error {
	if err == nil {
		return nil
	}
	var clientErr *cql.ClientError
	if errors.As(err, &clientErr) {
		msg := clientErr.Message
		if msg == "" {
			msg = clientErr.Code
		}
		return &DatabaseError{Code: clientErr.Code, Message: msg, Err: err}
	}
	return classifyCQLError(operation, err)
}

// NativePutItemCQL adapta o envelope de CloudAdapter_NativePutItem para a
// operacao nativa CQL. Numeros sao preservados como json.Number para manter o
// literal N byte-exato no codec attrs.
func NativePutItemCQL(ctx context.Context, handle *TableHandle, itemRaw, conditionExpr, namesRaw, valuesRaw string) error {
	if err := requireCQL(handle); err != nil {
		return err
	}
	item, err := DecodeItemPreserveNumbers(itemRaw)
	if err != nil {
		return err
	}
	names, err := decodeExpressionNames(namesRaw)
	if err != nil {
		return err
	}
	values, err := decodeExpressionValues(valuesRaw)
	if err != nil {
		return err
	}
	if err := cql.NativePutItem(ctx, handle.Session, handle.Schema, item, conditionExpr, names, values); err != nil {
		return classifyNativeCQLError("NATIVE_PUT_ITEM", err)
	}
	return nil
}

// NativeUpdateItemCQL adapta CloudAdapter_NativeUpdateItem. ReturnValues e
// repassado intacto; a resposta e o mapa plain que o binding Python transforma
// em {"Attributes": ...}.
func NativeUpdateItemCQL(ctx context.Context, handle *TableHandle, keyRaw, updateExpr, conditionExpr, namesRaw, valuesRaw, returnValues string) (Item, error) {
	if err := requireCQL(handle); err != nil {
		return nil, err
	}
	key, err := DecodeItemPreserveNumbers(keyRaw)
	if err != nil {
		return nil, err
	}
	names, err := decodeExpressionNames(namesRaw)
	if err != nil {
		return nil, err
	}
	values, err := decodeExpressionValues(valuesRaw)
	if err != nil {
		return nil, err
	}
	attrs, err := cql.NativeUpdateItem(ctx, handle.Session, handle.Schema, key, updateExpr, conditionExpr, names, values, returnValues)
	if err != nil {
		return nil, classifyNativeCQLError("NATIVE_UPDATE_ITEM", err)
	}
	if attrs == nil {
		return nil, nil
	}
	return Item(attrs), nil
}

// NativeDeleteItemCQL adapta CloudAdapter_NativeDeleteItem. returnValues e um
// campo opcional aditivo no envelope (vazio = NONE); ALL_OLD devolve o item
// previo exigido pela semantica da fachada.
func NativeDeleteItemCQL(ctx context.Context, handle *TableHandle, keyRaw, conditionExpr, namesRaw, valuesRaw, returnValues string) (Item, error) {
	if err := requireCQL(handle); err != nil {
		return nil, err
	}
	key, err := DecodeItemPreserveNumbers(keyRaw)
	if err != nil {
		return nil, err
	}
	names, err := decodeExpressionNames(namesRaw)
	if err != nil {
		return nil, err
	}
	values, err := decodeExpressionValues(valuesRaw)
	if err != nil {
		return nil, err
	}
	attrs, err := cql.NativeDeleteItem(ctx, handle.Session, handle.Schema, key, conditionExpr, names, values, returnValues)
	if err != nil {
		return nil, classifyNativeCQLError("NATIVE_DELETE_ITEM", err)
	}
	if attrs == nil {
		return nil, nil
	}
	return Item(attrs), nil
}

// NativeQueryCQL adapta CloudAdapter_NativeQuery. O binding Python ja decompoe
// KeyConditionExpression em pk/sk; a camada cql reconstroi a expressao sobre
// placeholders proprios e a traduz com o motor T038a.
func NativeQueryCQL(ctx context.Context, handle *TableHandle, pkField string, pkValue interface{}, skField, skCondition, indexName, filterExpr, namesRaw, valuesRaw, startKeyRaw string, limit int, scanForward, consistentRead bool) (*NativeQueryCQLResult, error) {
	if err := requireCQL(handle); err != nil {
		return nil, err
	}
	names, err := decodeExpressionNames(namesRaw)
	if err != nil {
		return nil, err
	}
	values, err := decodeExpressionValues(valuesRaw)
	if err != nil {
		return nil, err
	}
	startKey, err := decodeMapPreserveNumbers(startKeyRaw, "start_key")
	if err != nil {
		return nil, err
	}
	result, err := cql.NativeQuery(ctx, handle.Session, handle.Schema, pkField, pkValue, skField, skCondition, indexName, filterExpr, names, values, limit, startKey, scanForward, consistentRead)
	if err != nil {
		return nil, classifyNativeCQLError("NATIVE_QUERY", err)
	}
	items := make([]Item, len(result.Items))
	for i, item := range result.Items {
		items[i] = Item(item)
	}
	return &NativeQueryCQLResult{
		Items:            items,
		LastEvaluatedKey: result.LastEvaluatedKey,
		Count:            result.Count,
		ScannedCount:     result.ScannedCount,
	}, nil
}
