package cql

// Operacoes de item sobre uma tabela CQL, espelhando a semantica da fachada
// Python de producao (backend/db/cql_table.py + cql_codec.py + cql_derived.py):
//
//   - item = blob attrs (JSON autodescritivo, codec byte-exato) + colunas
//     tipadas nativas conforme o DDL. Campos cujo nome e coluna tipada vao
//     para a coluna; todo o resto vai para o blob.
//   - PutItem e INSERT completo (upsert de linha inteira): colunas tipadas
//     ausentes vao como NULL — apagam a celula, verdade do engine.
//   - UpdateItem e leitura-antes-de-escrita OBRIGATORIA: SELECT, merge,
//     re-encode, INSERT completo. Nunca UPDATE parcial de attrs.
//   - Consistencias por operacao via ConsistenciaPara (T037a): escritas e
//     leituras LocalOne, a leitura condicional do update LocalQuorum.
//
// Os itens que cruzam o envelope JSON do bridge sao dicts PLAIN (nao
// AttributeValue) — o contrato dos exports e inalterado. AVPlain/PlainDeAV
// espelham _av_plain/_plain_de_av da fachada Python na fronteira.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/gocql/gocql"
)

// ErrNaoEncontrado e retornado por GetItem quando a chave completa nao
// existe. O adapter mapeia para o codigo estavel NOT_FOUND do envelope.
var ErrNaoEncontrado = errors.New("item nao encontrado")

// ErrSemPartitionKey e retornado por uma query sem igualdade na partition
// key. A mensagem carrega o codigo estavel query_sem_partition_key.
var ErrSemPartitionKey = errors.New("query_sem_partition_key")

// Filter e um predicado simples campo/operador/valor, a forma que o parser
// de filter expression do bridge produz.
type Filter struct {
	Field    string
	Operator string
	Value    interface{}
}

// ---------------------------------------------------------------------------
// plain <-> AttributeValue (fronteira do envelope)
// ---------------------------------------------------------------------------

// AVPlain converte um valor Python/JSON puro em AttributeValue de 1 tag,
// espelhando _av_plain da fachada. Numeros chegam como json.Number quando o
// envelope decodifica preservando o literal — a forma N carrega o literal
// exato que o chamador escreveu ('5' para int, '5.0' para float), byte-exato
// com o que o Python serializaria. float64/int diretos (testes em Go) caem
// na mesma regra: integral sem ponto, fracionario no formato mais curto.
func AVPlain(valor interface{}) (map[string]interface{}, error) {
	switch v := valor.(type) {
	case nil:
		return map[string]interface{}{"NULL": true}, nil
	case bool:
		return map[string]interface{}{"BOOL": v}, nil
	case json.Number:
		return map[string]interface{}{"N": v.String()}, nil
	case int:
		return map[string]interface{}{"N": strconv.Itoa(v)}, nil
	case int64:
		return map[string]interface{}{"N": strconv.FormatInt(v, 10)}, nil
	case float64:
		return map[string]interface{}{"N": plainFloatRepr(v)}, nil
	case string:
		return map[string]interface{}{"S": v}, nil
	case []byte:
		return map[string]interface{}{"B": v}, nil
	case map[string]interface{}:
		m := make(map[string]interface{}, len(v))
		for k, sub := range v {
			av, err := AVPlain(sub)
			if err != nil {
				return nil, err
			}
			m[k] = av
		}
		return map[string]interface{}{"M": m}, nil
	case []interface{}:
		l := make([]interface{}, len(v))
		for i, sub := range v {
			av, err := AVPlain(sub)
			if err != nil {
				return nil, err
			}
			l[i] = av
		}
		return map[string]interface{}{"L": l}, nil
	}
	return nil, fmt.Errorf("%w: valor plain nao suportado: %T", ErrTipoDesconhecido, valor)
}

// plainFloatRepr reproduz str(int)/repr(float) do Python para um float64 que
// perdeu a distincao int/float no JSON: integral vira decimal sem ponto,
// fracionario no formato mais curto que faz round-trip.
func plainFloatRepr(f float64) string {
	if f == float64(int64(f)) && f >= -9e15 && f <= 9e15 {
		return strconv.FormatInt(int64(f), 10)
	}
	return pyFloatRepr(f, 64)
}

// PlainDeAV converte AttributeValue de volta ao valor plain do envelope,
// espelhando _plain_de_av com duas adaptacoes JSON: N vira numero JSON
// (int64 quando integral, float64 quando fracionario — o envelope nao tem
// Decimal) e sets viram listas ordenadas (JSON nao tem set).
func PlainDeAV(av map[string]interface{}) (interface{}, error) {
	tag, value, err := tagValue(av)
	if err != nil {
		return nil, err
	}
	switch tag {
	case "NULL":
		return nil, nil
	case "BOOL":
		return value, nil
	case "S":
		return value, nil
	case "N":
		s, err := asString(value)
		if err != nil {
			return nil, err
		}
		if i, err := strconv.ParseInt(s, 10, 64); err == nil {
			return i, nil
		}
		if f, err := strconv.ParseFloat(s, 64); err == nil {
			return f, nil
		}
		return s, nil
	case "B":
		return value, nil
	case "SS":
		items, err := asStringSlice(value)
		if err != nil {
			return nil, err
		}
		out := append([]string{}, items...)
		sort.Strings(out)
		return out, nil
	case "NS":
		items, err := asStringSlice(value)
		if err != nil {
			return nil, err
		}
		out := make([]interface{}, len(items))
		for i, s := range items {
			v, err := PlainDeAV(map[string]interface{}{"N": s})
			if err != nil {
				return nil, err
			}
			out[i] = v
		}
		return out, nil
	case "BS":
		return value, nil
	case "L":
		items, err := asAVList(value)
		if err != nil {
			return nil, err
		}
		out := make([]interface{}, len(items))
		for i, item := range items {
			v, err := PlainDeAV(item)
			if err != nil {
				return nil, err
			}
			out[i] = v
		}
		return out, nil
	case "M":
		m, err := asAVMapMap(value)
		if err != nil {
			return nil, err
		}
		out := make(map[string]interface{}, len(m))
		for k, item := range m {
			v, err := PlainDeAV(item)
			if err != nil {
				return nil, err
			}
			out[k] = v
		}
		return out, nil
	}
	return nil, fmt.Errorf("%w: %q", ErrTipoDesconhecido, tag)
}

// ---------------------------------------------------------------------------
// Coercao de coluna tipada (espelha coagir/datetime_de/_plain_col do Python)
// ---------------------------------------------------------------------------

// tipoBase remove o wrapper frozen<> (ortogonal ao valor).
func tipoBase(tipo string) string {
	t := strings.TrimSpace(strings.ToLower(tipo))
	for strings.HasPrefix(t, "frozen<") && strings.HasSuffix(t, ">") {
		t = t[len("frozen<") : len(t)-1]
	}
	return t
}

func tiposTempo(t string) bool { return t == "timestamp" || t == "date" }
func tiposInt(t string) bool {
	switch t {
	case "int", "bigint", "smallint", "tinyint", "counter":
		return true
	}
	return false
}
func tiposFloat(t string) bool { return t == "float" || t == "double" }

// datetimeDe converte AttributeValue em time.Time UTC — datetime_de do
// Python: 'S' ISO-8601, 'N' epoch (s, ou ms quando >= 1e12), string vazia e
// NULL viram nil (celula apagada).
func datetimeDe(av map[string]interface{}) (interface{}, error) {
	tag, value, err := tagValue(av)
	if err != nil {
		return nil, err
	}
	if tag == "NULL" {
		return nil, nil
	}
	if tag == "S" {
		texto, err := asString(value)
		if err != nil {
			return nil, err
		}
		texto = strings.TrimSpace(texto)
		if texto == "" {
			return nil, nil
		}
		return parseISOUTC(texto)
	}
	if tag == "N" {
		s, err := asString(value)
		if err != nil {
			return nil, err
		}
		num, err := strconv.ParseFloat(s, 64)
		if err != nil {
			return nil, fmt.Errorf("epoch invalido para timestamp: %q", s)
		}
		if num >= 1e12 || num <= -1e12 { // epoch em milissegundos
			num /= 1000.0
		}
		sec := int64(num)
		nsec := int64((num - float64(sec)) * 1e9)
		return time.Unix(sec, nsec).UTC(), nil
	}
	return nil, fmt.Errorf("tag %q nao vira timestamp", tag)
}

// parseISOUTC aceita ISO-8601 com ou sem timezone; naive assume UTC, como o
// datetime.fromisoformat + replace(tzinfo=utc) do Python.
func parseISOUTC(texto string) (time.Time, error) {
	layouts := []string{
		time.RFC3339Nano,
		"2006-01-02T15:04:05.999999999Z07:00",
		"2006-01-02T15:04:05.999999999",
		"2006-01-02T15:04:05",
		"2006-01-02 15:04:05.999999999",
		"2006-01-02 15:04:05",
		"2006-01-02",
	}
	for _, layout := range layouts {
		if ts, err := time.Parse(layout, texto); err == nil {
			return ts.UTC(), nil
		}
	}
	return time.Time{}, fmt.Errorf("ISO-8601 invalido para timestamp: %q", texto)
}

// Coagir converte AttributeValue no valor nativo que o driver aceita para o
// tipo CQL — coagir do Python. NULL vira nil (apaga a celula).
func Coagir(tipo string, av map[string]interface{}) (interface{}, error) {
	tag, value, err := tagValue(av)
	if err != nil {
		return nil, err
	}
	if tag == "NULL" {
		return nil, nil
	}
	t := tipoBase(tipo)
	switch {
	case strings.HasPrefix(t, "set<") || strings.HasPrefix(t, "list<") || strings.HasPrefix(t, "map<"):
		// Colecoes nao aparecem em coluna de chave do DDL engagerise; o valor
		// nativo estrutural e suficiente para o driver.
		return PythonValue(av)
	case tiposTempo(t):
		return datetimeDe(av)
	case t == "boolean":
		b, ok := value.(bool)
		if !ok {
			return nil, fmt.Errorf("%w: esperado bool para boolean, obtido %T", ErrTipoDesconhecido, value)
		}
		return b, nil
	case tiposInt(t):
		s, err := asString(value)
		if err != nil {
			if b, ok := value.(bool); ok && tag == "BOOL" {
				_ = b
			}
			return nil, err
		}
		f, err := strconv.ParseFloat(s, 64)
		if err != nil {
			return nil, fmt.Errorf("valor %q nao coage a %s", s, t)
		}
		return int64(f), nil
	case tiposFloat(t):
		s, err := asString(value)
		if err != nil {
			return nil, err
		}
		return strconv.ParseFloat(s, 64)
	case t == "decimal":
		return asString(value)
	case t == "blob":
		return asBytes(value)
	default:
		// text/varchar/ascii e qualquer outro escalar: python_value — S e N
		// permanecem string.
		return PythonValue(av)
	}
}

// isoPython formata time.Time UTC como datetime.isoformat() do Python:
// sem fracao quando microssegundo e zero, 6 digitos quando nao.
func isoPython(ts time.Time) string {
	ts = ts.UTC()
	if ts.Nanosecond() == 0 {
		return ts.Format("2006-01-02T15:04:05+00:00")
	}
	micros := ts.Nanosecond() / 1000
	return fmt.Sprintf("%s.%06d+00:00", ts.Format("2006-01-02T15:04:05"), micros)
}

// PlainCol converte o valor nativo de uma coluna tipada na forma plain que o
// chamador escreveria — _plain_col da fachada, incluindo a excecao medida:
// expires_at volta epoch inteiro, os demais timestamp voltam ISO-8601 UTC.
func PlainCol(col, tipo string, valor interface{}) (interface{}, error) {
	if valor == nil {
		return nil, nil
	}
	t := tipoBase(tipo)
	switch {
	case tiposTempo(t):
		ts, ok := valor.(time.Time)
		if !ok {
			return fmt.Sprint(valor), nil
		}
		ts = ts.UTC()
		if col == "expires_at" {
			return ts.Unix(), nil
		}
		return isoPython(ts), nil
	case t == "boolean":
		if b, ok := valor.(bool); ok {
			return b, nil
		}
		return valor, nil
	case tiposInt(t):
		switch n := valor.(type) {
		case int:
			return int64(n), nil
		case int64:
			return n, nil
		case int32:
			return int64(n), nil
		}
		return valor, nil
	case tiposFloat(t):
		switch n := valor.(type) {
		case float64:
			return n, nil
		case float32:
			return float64(n), nil
		}
		return valor, nil
	case t == "blob":
		return valor, nil
	default:
		if s, ok := valor.(string); ok {
			return s, nil
		}
		return valor, nil
	}
}

// ---------------------------------------------------------------------------
// encode/decode de linha (encode_item/decode_row + coagir/PlainCol)
// ---------------------------------------------------------------------------

// EncodeRow particiona o item plain em colunas tipadas nativas + blob attrs,
// espelhando encodar_row do Python: attrs SEMPRE presente (um blob ausente
// deixaria o attrs antigo intacto no disco); coluna tipada ausente no item
// vira nil — NULL apaga a celula no INSERT completo.
func EncodeRow(item map[string]interface{}, schema *TableSchema) (map[string]interface{}, error) {
	typed := schema.TypedColumns()
	avItem := make(map[string]interface{}, len(item))
	for name, plain := range item {
		av, err := AVPlain(plain)
		if err != nil {
			return nil, err
		}
		avItem[name] = av
	}

	// O blob carrega apenas o que NAO e coluna tipada.
	blobAttrs := make(map[string]interface{}, len(avItem))
	for name, av := range avItem {
		if _, isTyped := typed[name]; !isTyped {
			blobAttrs[name] = av
		}
	}
	blob, err := BlobDumps(blobAttrs)
	if err != nil {
		return nil, err
	}

	row := make(map[string]interface{}, len(typed)+1)
	for col, tipo := range typed {
		if rawAV, ok := avItem[col]; ok {
			av, ok := rawAV.(map[string]interface{})
			if !ok {
				return nil, fmt.Errorf("coluna %s: %w: AttributeValue esperado, obtido %T", col, ErrTipoDesconhecido, rawAV)
			}
			nativo, err := Coagir(tipo, av)
			if err != nil {
				return nil, fmt.Errorf("coluna %s: %w", col, err)
			}
			row[col] = nativo
		} else {
			row[col] = nil
		}
	}
	if _, hasAttrs := schema.Columns["attrs"]; hasAttrs {
		row["attrs"] = blob
	}
	return row, nil
}

// DecodeRow reconverte uma row nativa do driver no item plain — decode_row +
// _plain_col da fachada. Coluna tipada NULL e atributo ausente.
func DecodeRow(row map[string]interface{}, schema *TableSchema) (map[string]interface{}, error) {
	typed := schema.TypedColumns()
	item := map[string]interface{}{}
	if raw, ok := row["attrs"]; ok && raw != nil {
		if texto, ok := raw.(string); ok && texto != "" {
			blobItem, err := BlobLoads(texto)
			if err != nil {
				return nil, err
			}
			for name, rawAV := range blobItem {
				av, ok := rawAV.(map[string]interface{})
				if !ok {
					return nil, fmt.Errorf("%w: AttributeValue esperado em %q, obtido %T", ErrTipoDesconhecido, name, rawAV)
				}
				plain, err := PlainDeAV(av)
				if err != nil {
					return nil, err
				}
				item[name] = plain
			}
		}
	}
	for col, tipo := range typed {
		valor, ok := row[col]
		if !ok || valor == nil {
			continue
		}
		plain, err := PlainCol(col, tipo, valor)
		if err != nil {
			return nil, err
		}
		if plain != nil {
			item[col] = plain
		}
	}
	return item, nil
}

// ---------------------------------------------------------------------------
// Operacoes
// ---------------------------------------------------------------------------

// keyBinds extrai os valores de bind da chave completa (pk + clustering)
// a partir de um mapa de chaves plain, coagidos ao tipo da coluna.
func keyBinds(keys map[string]interface{}, schema *TableSchema) ([]interface{}, error) {
	cols := []string{schema.PartitionKey.Name}
	if schema.HasClustering {
		cols = append(cols, schema.ClusteringKey.Name)
	}
	binds := make([]interface{}, 0, len(cols))
	for _, col := range cols {
		plain, ok := keys[col]
		if !ok {
			return nil, fmt.Errorf("chave %q ausente no mapa de chaves", col)
		}
		av, err := AVPlain(plain)
		if err != nil {
			return nil, err
		}
		nativo, err := Coagir(schema.Columns[col], av)
		if err != nil {
			return nil, fmt.Errorf("chave %s: %w", col, err)
		}
		binds = append(binds, nativo)
	}
	return binds, nil
}

func whereKey(schema *TableSchema) string {
	clause := schema.PartitionKey.Name + " = ?"
	if schema.HasClustering {
		clause += " AND " + schema.ClusteringKey.Name + " = ?"
	}
	return clause
}

func tableRef(schema *TableSchema) string {
	return schema.Keyspace + "." + schema.Table
}

func consistencia(sess *gocql.Session, operacao string, cql string, args ...interface{}) *gocql.Query {
	nivel, err := ConsistenciaPara(operacao)
	if err != nil {
		nivel = gocql.LocalOne // inalcancavel: operacoes fixas nas chamadas
	}
	return sess.Query(cql, args...).Consistency(nivel)
}

// InsertRow executa o INSERT completo da row nativa (upsert de linha
// inteira). Colunas em ordem ordenada — statement deterministica.
func InsertRow(ctx context.Context, sess *gocql.Session, schema *TableSchema, row map[string]interface{}) error {
	cols := make([]string, 0, len(row))
	for col := range row {
		cols = append(cols, col)
	}
	sort.Strings(cols)
	placeholders := make([]string, len(cols))
	binds := make([]interface{}, len(cols))
	for i, col := range cols {
		placeholders[i] = "?"
		binds[i] = row[col]
	}
	cql := fmt.Sprintf("INSERT INTO %s (%s) VALUES (%s)",
		tableRef(schema), strings.Join(cols, ", "), strings.Join(placeholders, ", "))
	return consistencia(sess, "escrita", cql, binds...).WithContext(ctx).Exec()
}

// scanRowsNullable le todas as rows de um iterador preservando NULL. O
// MapScan generico do gocql scanneia em valores concretos (string, time.Time,
// bool, int64...) e perde a distincao NULL/zero-value: uma celula textual NULL
// volta "" e um timestamp NULL volta o zero time. Aqui cada coluna recebe um
// destino ponteiro-para-ponteiro, forma nullable suportada pelo driver: NULL
// mantem o ponteiro interno nil; valor presente — inclusive "", false, 0 ou o
// zero time real — aloca o ponteiro e decodifica normalmente. O valor exposto
// no mapa segue a mesma forma concreta do MapScan para celulas nao-nulas.
func scanRowsNullable(iter *gocql.Iter) ([]map[string]interface{}, error) {
	if iter == nil {
		return nil, fmt.Errorf("iterador CQL nulo")
	}
	shape, err := iter.RowData()
	if err != nil {
		iter.Close()
		return nil, err
	}
	rows := []map[string]interface{}{}
	for {
		dest := make([]interface{}, len(shape.Values))
		holders := make([]reflect.Value, len(shape.Values))
		for i, proto := range shape.Values {
			// proto e o destino concreto que RowData usaria (*string, *time.Time,
			// **inf.Dec...). reflect.New(typeOf(proto)) cria um ponteiro a mais,
			// que e exatamente a forma nullable reconhecida por gocql.Unmarshal.
			holder := reflect.New(reflect.TypeOf(proto))
			dest[i] = holder.Interface()
			holders[i] = holder
		}
		if !iter.Scan(dest...) {
			break
		}
		row := make(map[string]interface{}, len(shape.Columns))
		for i, col := range shape.Columns {
			scanned := holders[i].Elem()
			if scanned.IsNil() {
				row[col] = nil
				continue
			}
			// RowData.rowMap desreferencia uma vez o destino original. scanned tem
			// o tipo desse destino original; reproduzir o mesmo passo preserva as
			// formas concretas esperadas pelos decoders (string, time.Time, bool,
			// int64, *inf.Dec etc.).
			row[col] = reflect.Indirect(scanned).Interface()
		}
		rows = append(rows, row)
	}
	if err := iter.Close(); err != nil {
		return nil, err
	}
	return rows, nil
}

// scanRowNullable executa uma query de uma unica row com scan nullable;
// found false quando ausente.
func scanRowNullable(query *gocql.Query) (map[string]interface{}, bool, error) {
	rows, err := scanRowsNullable(query.Iter())
	if err != nil {
		return nil, false, err
	}
	if len(rows) == 0 {
		return nil, false, nil
	}
	return rows[0], true, nil
}

// selectRow le a row nativa pela chave completa; found false quando ausente.
func selectRow(ctx context.Context, sess *gocql.Session, schema *TableSchema, keys map[string]interface{}, operacao string) (map[string]interface{}, bool, error) {
	binds, err := keyBinds(keys, schema)
	if err != nil {
		return nil, false, err
	}
	cql := fmt.Sprintf("SELECT * FROM %s WHERE %s", tableRef(schema), whereKey(schema))
	return scanRowNullable(consistencia(sess, operacao, cql, binds...).WithContext(ctx))
}

// PutItemCQL escreve o item inteiro: INSERT completo com attrs blob +
// colunas tipadas (ausentes como NULL — substituicao total, sem sobras).
func PutItemCQL(ctx context.Context, sess *gocql.Session, schema *TableSchema, item map[string]interface{}) error {
	if len(item) == 0 {
		return fmt.Errorf("item nao pode ser vazio")
	}
	row, err := EncodeRow(item, schema)
	if err != nil {
		return err
	}
	return InsertRow(ctx, sess, schema, row)
}

// GetItemCQL le o item pela chave completa e decodifica para plain.
// ErrNaoEncontrado quando a chave nao existe.
func GetItemCQL(ctx context.Context, sess *gocql.Session, schema *TableSchema, keys map[string]interface{}) (map[string]interface{}, error) {
	row, found, err := selectRow(ctx, sess, schema, keys, "leitura")
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, ErrNaoEncontrado
	}
	return DecodeRow(row, schema)
}

// DeleteItemCQL remove a linha pela chave completa.
func DeleteItemCQL(ctx context.Context, sess *gocql.Session, schema *TableSchema, keys map[string]interface{}) error {
	binds, err := keyBinds(keys, schema)
	if err != nil {
		return err
	}
	cql := fmt.Sprintf("DELETE FROM %s WHERE %s", tableRef(schema), whereKey(schema))
	return consistencia(sess, "escrita", cql, binds...).WithContext(ctx).Exec()
}

// UpdateItemCQL e leitura-antes-de-escrita OBRIGATORIA (invariante
// constitucional): SELECT com consistencia de leitura condicional, merge dos
// campos no item plain, re-encode e INSERT completo. Nunca UPDATE parcial
// de attrs.
func UpdateItemCQL(ctx context.Context, sess *gocql.Session, schema *TableSchema, keys map[string]interface{}, updates map[string]interface{}) error {
	row, found, err := selectRow(ctx, sess, schema, keys, "leitura_condicional")
	if err != nil {
		return err
	}
	if !found {
		return ErrNaoEncontrado
	}
	existing, err := DecodeRow(row, schema)
	if err != nil {
		return err
	}
	for k, v := range updates {
		existing[k] = v
	}
	// As chaves prevalecem sobre qualquer colisao acidental nos updates.
	for k, v := range keys {
		existing[k] = v
	}
	return PutItemCQL(ctx, sess, schema, existing)
}

// PartitionKeyFilter localiza a igualdade na partition key entre os filtros;
// ErrSemPartitionKey quando ausente — o codigo estavel query_sem_partition_key.
func PartitionKeyFilter(schema *TableSchema, filters []Filter) (interface{}, error) {
	for _, f := range filters {
		if f.Field == schema.PartitionKey.Name && f.Operator == "=" {
			av, err := AVPlain(f.Value)
			if err != nil {
				return nil, err
			}
			return Coagir(schema.Columns[schema.PartitionKey.Name], av)
		}
	}
	return nil, fmt.Errorf("%w: a query exige igualdade na partition key %q",
		ErrSemPartitionKey, schema.PartitionKey.Name)
}

// SelectRows executa o SELECT de Query/Scan e devolve os itens plain
// decodificados. Pushdown: igualdade na partition key (quando presente) e
// predicados =, <, <=, >, >= no clustering — o ultimo clustering do modelo
// 1PK+1SK. Os demais filtros ficam para avaliacao client-side pelo chamador
// (matchesFilters do adapter), o mesmo criterio do path docstore.
func SelectRows(ctx context.Context, sess *gocql.Session, schema *TableSchema, filters []Filter) ([]map[string]interface{}, error) {
	where := []string{}
	binds := []interface{}{}

	pkValue, err := PartitionKeyFilter(schema, filters)
	if err == nil {
		where = append(where, schema.PartitionKey.Name+" = ?")
		binds = append(binds, pkValue)
	}
	if schema.HasClustering {
		for _, f := range filters {
			if f.Field != schema.ClusteringKey.Name {
				continue
			}
			switch f.Operator {
			case "=", "<", "<=", ">", ">=":
				av, err := AVPlain(f.Value)
				if err != nil {
					return nil, err
				}
				nativo, err := Coagir(schema.Columns[schema.ClusteringKey.Name], av)
				if err != nil {
					return nil, err
				}
				where = append(where, schema.ClusteringKey.Name+" "+f.Operator+" ?")
				binds = append(binds, nativo)
			}
		}
	}

	cql := "SELECT * FROM " + tableRef(schema)
	if len(where) > 0 {
		cql += " WHERE " + strings.Join(where, " AND ")
	}

	iter := consistencia(sess, "leitura", cql, binds...).WithContext(ctx).Iter()
	rows, err := scanRowsNullable(iter)
	if err != nil {
		return nil, err
	}
	items := make([]map[string]interface{}, 0, len(rows))
	for _, row := range rows {
		item, err := DecodeRow(row, schema)
		if err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, nil
}
