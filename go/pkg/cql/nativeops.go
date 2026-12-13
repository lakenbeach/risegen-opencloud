package cql

// Operacoes nativas boto3-shaped sobre CQL (spec 009, T038b).
//
// Este arquivo espelha a fachada Python de producao backend/db/cql_table.py:
// ConditionExpression como LWT ou CAS do blob attrs, UpdateExpression
// SET/REMOVE/ADD com leitura-antes-de-escrita, ReturnValues, query de
// particao com begins_with, ScanIndexForward, filtro client-side e cursor
// keyset. O codec blob e a traducao de expressoes sao os modulos T037c/T038a
// deste mesmo pacote — nao ha codec nem tradutor paralelo aqui.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/gocql/gocql"
)

// ClientError carrega o shape estavel da botocore.ClientError que a fachada
// Python levanta. O adapter serializa Code sem rebaixar para NOT_FOUND: o
// binding Python propaga o code do envelope ao chamador.
type ClientError struct {
	Code    string
	Message string
}

func (e *ClientError) Error() string {
	if e.Message == "" {
		return e.Code
	}
	return e.Code + ": " + e.Message
}

func clientError(code, message string) *ClientError {
	return &ClientError{Code: code, Message: message}
}

func conditionalFailed() *ClientError {
	return clientError("ConditionalCheckFailedException", "")
}

func validationError(message string) *ClientError {
	return clientError("ValidationException", message)
}

// ErrExpressaoInvalida normaliza a recusa do tradutor em ValidationException,
// como _guarda_expr faz na fachada Python.
func erroExpressao(err error) error {
	var recusada *ExpressaoRecusada
	if errors.As(err, &recusada) {
		return validationError(recusada.Error())
	}
	return err
}

// ---------------------------------------------------------------------------
// Item AttributeValue <-> plain / row CQL
// ---------------------------------------------------------------------------

func avItemFromPlain(item map[string]interface{}) (map[string]interface{}, error) {
	out := make(map[string]interface{}, len(item))
	for name, plain := range item {
		av, err := AVPlain(plain)
		if err != nil {
			return nil, err
		}
		out[name] = av
	}
	return out, nil
}

func plainItemFromAV(item map[string]interface{}) (map[string]interface{}, error) {
	out := make(map[string]interface{}, len(item))
	for name, raw := range item {
		av, ok := raw.(map[string]interface{})
		if !ok {
			return nil, fmt.Errorf("%w: AttributeValue esperado em %q", ErrTipoDesconhecido, name)
		}
		plain, err := PlainDeAV(av)
		if err != nil {
			return nil, err
		}
		out[name] = plain
	}
	return out, nil
}

func avFromNativeColumn(tipo string, valor interface{}) (map[string]interface{}, error) {
	t := tipoBase(tipo)
	switch {
	case tiposTempo(t):
		if ts, ok := valor.(time.Time); ok {
			return map[string]interface{}{"S": isoPython(ts)}, nil
		}
		return map[string]interface{}{"S": fmt.Sprint(valor)}, nil
	case t == "boolean":
		b, _ := valor.(bool)
		return map[string]interface{}{"BOOL": b}, nil
	case tiposInt(t) || tiposFloat(t) || t == "decimal":
		switch n := valor.(type) {
		case int:
			return map[string]interface{}{"N": strconv.Itoa(n)}, nil
		case int32:
			return map[string]interface{}{"N": strconv.FormatInt(int64(n), 10)}, nil
		case int64:
			return map[string]interface{}{"N": strconv.FormatInt(n, 10)}, nil
		case float32:
			return map[string]interface{}{"N": strconv.FormatFloat(float64(n), 'f', -1, 32)}, nil
		case float64:
			return map[string]interface{}{"N": strconv.FormatFloat(n, 'f', -1, 64)}, nil
		default:
			return map[string]interface{}{"N": fmt.Sprint(valor)}, nil
		}
	case t == "blob":
		if b, ok := valor.([]byte); ok {
			return map[string]interface{}{"B": b}, nil
		}
		return nil, fmt.Errorf("%w: blob nativo inesperado %T", ErrTipoDesconhecido, valor)
	default:
		return map[string]interface{}{"S": fmt.Sprint(valor)}, nil
	}
}

// encodeRowAV e encodar_row da fachada: item AttributeValue -> row completa,
// colunas tipadas ausentes como nil (NULL apaga a celula) e blob attrs sempre
// reescrito quando a coluna existe. Preservar AV aqui e o que mantem a escala
// lexical de N ('5.0') igual ao Python durante update merge/re-encode.
func encodeRowAV(itemAV map[string]interface{}, schema *TableSchema) (map[string]interface{}, error) {
	typed := schema.TypedColumns()
	blobAttrs := make(map[string]interface{}, len(itemAV))
	for name, av := range itemAV {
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
		if raw, ok := itemAV[col]; ok {
			av, ok := raw.(map[string]interface{})
			if !ok {
				return nil, fmt.Errorf("coluna %s: %w: AttributeValue esperado", col, ErrTipoDesconhecido)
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

func attrsText(raw interface{}) string {
	switch v := raw.(type) {
	case string:
		return v
	case []byte:
		return string(v)
	default:
		return ""
	}
}

// decodeRowAV e item_de_row: blob attrs primeiro, colunas tipadas nao-null
// por cima. Timestamp vira S ISO porque AV nao tem tag temporal.
func decodeRowAV(row map[string]interface{}, schema *TableSchema) (map[string]interface{}, error) {
	item := map[string]interface{}{}
	if raw, ok := row["attrs"]; ok && raw != nil {
		if texto := attrsText(raw); texto != "" {
			attrs, err := BlobLoads(texto)
			if err != nil {
				return nil, err
			}
			for name, av := range attrs {
				item[name] = av
			}
		}
	}
	for col, tipo := range schema.TypedColumns() {
		valor, ok := row[col]
		if !ok || valor == nil {
			continue
		}
		// gocql MapScan materializa timestamp NULL como o zero time quando o
		// destino e mapa generico; a fachada Python recebe None e omite a
		// celula. Zero time real e um valor Cassandra valido, mas fora do
		// dominio operacional do DDL e indistinguivel na fronteira do driver —
		// conformamos a omissao ao Python.
		if ts, isTime := valor.(time.Time); isTime && ts.IsZero() && tiposTempo(tipoBase(tipo)) {
			continue
		}
		av, err := avFromNativeColumn(tipo, valor)
		if err != nil {
			return nil, err
		}
		item[col] = av
	}
	return item, nil
}

func keyColumns(schema *TableSchema) []string {
	cols := []string{schema.PartitionKey.Name}
	if schema.HasClustering {
		cols = append(cols, schema.ClusteringKey.Name)
	}
	return cols
}

func checkNativeKey(key map[string]interface{}, schema *TableSchema) error {
	faltantes := []string{}
	for _, col := range keyColumns(schema) {
		if _, ok := key[col]; !ok {
			faltantes = append(faltantes, col)
		}
	}
	if len(faltantes) > 0 {
		return validationError("chave incompleta: " + strings.Join(faltantes, ", "))
	}
	return nil
}

func selectNativeRow(ctx context.Context, sess *gocql.Session, schema *TableSchema, key map[string]interface{}, consistent bool) (map[string]interface{}, bool, error) {
	operacao := "leitura"
	if consistent {
		operacao = "leitura_condicional"
	}
	return selectRow(ctx, sess, schema, key, operacao)
}

func execLWT(ctx context.Context, sess *gocql.Session, statement string, args ...interface{}) error {
	serial, err := ConsistenciaSerialPara("lwt")
	if err != nil {
		return err
	}
	q := consistencia(sess, "escrita", statement, args...).WithContext(ctx).SerialConsistency(serial)
	applied, err := q.MapScanCAS(map[string]interface{}{})
	if err != nil {
		return err
	}
	if !applied {
		return conditionalFailed()
	}
	return nil
}

func insertNativeRow(ctx context.Context, sess *gocql.Session, schema *TableSchema, row map[string]interface{}, lwt bool) error {
	cols := make([]string, 0, len(row))
	for col := range row {
		cols = append(cols, col)
	}
	sort.Strings(cols)
	marks := make([]string, len(cols))
	binds := make([]interface{}, len(cols))
	for i, col := range cols {
		marks[i] = "?"
		binds[i] = row[col]
	}
	statement := fmt.Sprintf("INSERT INTO %s (%s) VALUES (%s)", tableRef(schema), strings.Join(cols, ", "), strings.Join(marks, ", "))
	if lwt {
		return execLWT(ctx, sess, statement+" IF NOT EXISTS", binds...)
	}
	return consistencia(sess, "escrita", statement, binds...).WithContext(ctx).Exec()
}

func updatePutStatement(schema *TableSchema, row map[string]interface{}) (string, []interface{}) {
	keySet := map[string]bool{}
	for _, col := range keyColumns(schema) {
		keySet[col] = true
	}
	setCols := make([]string, 0, len(row))
	for col := range row {
		if !keySet[col] {
			setCols = append(setCols, col)
		}
	}
	sort.Strings(setCols)
	sets := make([]string, len(setCols))
	binds := make([]interface{}, len(setCols))
	for i, col := range setCols {
		sets[i] = col + " = ?"
		binds[i] = row[col]
	}
	return fmt.Sprintf("UPDATE %s SET %s WHERE %s", tableRef(schema), strings.Join(sets, ", "), whereKey(schema)), binds
}

func attrsCAS(oldRow map[string]interface{}, found bool) (string, []interface{}) {
	if !found || oldRow["attrs"] == nil {
		return " IF attrs = null", nil
	}
	return " IF attrs = ?", []interface{}{oldRow["attrs"]}
}

// ---------------------------------------------------------------------------
// FilterExpression / predicados locais (mesmo avaliador da fachada)
// ---------------------------------------------------------------------------

func valorToken(valores map[string]interface{}, tok string) interface{} {
	if strings.HasPrefix(tok, ":") {
		return valores[tok]
	}
	return tok
}

func numeroRat(v interface{}) (*big.Rat, bool) {
	var s string
	switch n := v.(type) {
	case json.Number:
		s = n.String()
	case string:
		s = n
	case int:
		s = strconv.Itoa(n)
	case int64:
		s = strconv.FormatInt(n, 10)
	case int32:
		s = strconv.FormatInt(int64(n), 10)
	case float64:
		s = strconv.FormatFloat(n, 'g', -1, 64)
	case float32:
		s = strconv.FormatFloat(float64(n), 'g', -1, 32)
	default:
		return nil, false
	}
	r, ok := new(big.Rat).SetString(s)
	return r, ok
}

func valoresIguais(a, b interface{}) bool {
	if ra, oka := numeroRat(a); oka {
		if rb, okb := numeroRat(b); okb {
			return ra.Cmp(rb) == 0
		}
	}
	return fmt.Sprint(a) == fmt.Sprint(b) && (a != nil) == (b != nil)
}

func comparaPlain(atual, alvo interface{}, op string) bool {
	if op == "=" {
		return valoresIguais(atual, alvo)
	}
	if op == "<>" {
		return !valoresIguais(atual, alvo)
	}
	if atual == nil || alvo == nil {
		return false
	}
	if ra, oka := numeroRat(atual); oka {
		if rb, okb := numeroRat(alvo); okb {
			cmp := ra.Cmp(rb)
			switch op {
			case "<":
				return cmp < 0
			case "<=":
				return cmp <= 0
			case ">":
				return cmp > 0
			case ">=":
				return cmp >= 0
			}
		}
	}
	as, aok := atual.(string)
	bs, bok := alvo.(string)
	if !aok || !bok {
		return false
	}
	switch op {
	case "<":
		return as < bs
	case "<=":
		return as <= bs
	case ">":
		return as > bs
	case ">=":
		return as >= bs
	}
	return false
}

func avaliaPredicadoNativo(toks []string, nomes map[string]string, valores map[string]interface{}, item map[string]interface{}) (bool, error) {
	if len(toks) == 4 && (toks[0] == "attribute_exists" || toks[0] == "attribute_not_exists") && toks[1] == "(" && toks[3] == ")" {
		nome, err := resolverToken(toks[2], nomes)
		if err != nil {
			return false, erroExpressao(err)
		}
		v, presente := item[nome]
		existe := presente && v != nil
		if toks[0] == "attribute_exists" {
			return existe, nil
		}
		return !existe, nil
	}
	if len(toks) == 6 && (toks[0] == "begins_with" || toks[0] == "contains") && toks[1] == "(" && toks[3] == "," && toks[5] == ")" {
		nome, err := resolverToken(toks[2], nomes)
		if err != nil {
			return false, erroExpressao(err)
		}
		alvo := valorToken(valores, toks[4])
		atual := item[nome]
		as, aok := atual.(string)
		bs, bok := alvo.(string)
		if toks[0] == "begins_with" {
			return aok && bok && strings.HasPrefix(as, bs), nil
		}
		if aok {
			return strings.Contains(as, fmt.Sprint(alvo)), nil
		}
		if lista, ok := atual.([]interface{}); ok {
			for _, elem := range lista {
				if valoresIguais(elem, alvo) {
					return true, nil
				}
			}
		}
		return false, nil
	}
	if len(toks) == 3 && operadoresComparacao[toks[1]] {
		nome, err := resolverToken(toks[0], nomes)
		if err != nil {
			return false, erroExpressao(err)
		}
		return comparaPlain(item[nome], valorToken(valores, toks[2]), toks[1]), nil
	}
	return false, validationError("expressao fora do conjunto suportado: " + strings.Join(toks, " "))
}

func avaliaFiltroNativo(expressao string, nomes map[string]string, valores map[string]interface{}, item map[string]interface{}) (bool, error) {
	if strings.TrimSpace(expressao) == "" {
		return true, nil
	}
	toks, err := tokensExpressao(expressao)
	if err != nil {
		return false, erroExpressao(err)
	}
	acc, _, err := avaliaOuNativo(toks, nomes, valores, item, 0)
	return acc, err
}

func avaliaOuNativo(toks []string, nomes map[string]string, valores map[string]interface{}, item map[string]interface{}, i int) (bool, int, error) {
	acc, pos, err := avaliaENativo(toks, nomes, valores, item, i)
	if err != nil {
		return false, pos, err
	}
	for pos < len(toks) && (toks[pos] == "OR" || toks[pos] == "or") {
		prox, next, err := avaliaENativo(toks, nomes, valores, item, pos+1)
		if err != nil {
			return false, next, err
		}
		acc = acc || prox
		pos = next
	}
	return acc, pos, nil
}

func avaliaENativo(toks []string, nomes map[string]string, valores map[string]interface{}, item map[string]interface{}, i int) (bool, int, error) {
	acc, pos, err := avaliaAtomNativo(toks, nomes, valores, item, i)
	if err != nil {
		return false, pos, err
	}
	for pos < len(toks) && (toks[pos] == "AND" || toks[pos] == "and") {
		prox, next, err := avaliaAtomNativo(toks, nomes, valores, item, pos+1)
		if err != nil {
			return false, next, err
		}
		acc = acc && prox
		pos = next
	}
	return acc, pos, nil
}

func avaliaAtomNativo(toks []string, nomes map[string]string, valores map[string]interface{}, item map[string]interface{}, i int) (bool, int, error) {
	neg := false
	for i < len(toks) && (toks[i] == "NOT" || toks[i] == "not") {
		neg = !neg
		i++
	}
	if i < len(toks) && toks[i] == "(" {
		prof := 0
		j := i
		for j < len(toks) {
			if toks[j] == "(" {
				prof++
			} else if toks[j] == ")" {
				prof--
				if prof == 0 {
					break
				}
			}
			j++
		}
		if j >= len(toks) {
			return false, i, validationError("parenteses mal formados")
		}
		acc, _, err := avaliaOuNativo(toks[i+1:j], nomes, valores, item, 0)
		if err != nil {
			return false, j + 1, err
		}
		if neg {
			acc = !acc
		}
		return acc, j + 1, nil
	}
	fim := i
	for fim < len(toks) && toks[fim] != "AND" && toks[fim] != "and" && toks[fim] != "OR" && toks[fim] != "or" {
		fim++
	}
	acc, err := avaliaPredicadoNativo(toks[i:fim], nomes, valores, item)
	if err != nil {
		return false, fim, err
	}
	if neg {
		acc = !acc
	}
	return acc, fim, nil
}

// ---------------------------------------------------------------------------
// ConditionExpression -> LWT/CAS attrs
// ---------------------------------------------------------------------------

type attrsCondition struct {
	kind string // func | cmp
	name string
	op   string
	tok  string
}

type conditionPlan struct {
	cql       string
	binds     []interface{}
	attrsCond *attrsCondition
}

func predicadoAttrs(expressao string, nomes map[string]string) (*attrsCondition, error) {
	toks, err := tokensExpressao(expressao)
	if err != nil {
		return nil, erroExpressao(err)
	}
	if len(toks) == 4 && (toks[0] == "attribute_exists" || toks[0] == "attribute_not_exists") {
		nome, err := resolverToken(toks[2], nomes)
		if err != nil {
			return nil, erroExpressao(err)
		}
		return &attrsCondition{kind: "func", name: nome, op: toks[0]}, nil
	}
	if len(toks) == 3 && operadoresComparacao[toks[1]] {
		nome, err := resolverToken(toks[0], nomes)
		if err != nil {
			return nil, erroExpressao(err)
		}
		return &attrsCondition{kind: "cmp", name: nome, op: toks[1], tok: toks[2]}, nil
	}
	return nil, validationError("condicao fora do conjunto suportado")
}

func traduzCondicaoNativa(expressao string, nomes map[string]string, valores map[string]interface{}, schema *TableSchema, operacao string) (*conditionPlan, error) {
	if strings.TrimSpace(expressao) == "" {
		return &conditionPlan{}, nil
	}
	trad, err := TraduzirCondicao(expressao, nomes, schema.Table, true, operacao)
	if err != nil {
		var recusada *ExpressaoRecusada
		if !errors.As(err, &recusada) || recusada.Code != "fora_de_escopo" {
			return nil, erroExpressao(err)
		}
		trad, err = TraduzirCondicao(expressao, nomes, schema.Table, false, operacao)
		if err != nil {
			return nil, erroExpressao(err)
		}
	}
	if len(trad.EmAttrs) > 0 {
		pred, err := predicadoAttrs(expressao, nomes)
		if err != nil {
			return nil, err
		}
		return &conditionPlan{attrsCond: pred}, nil
	}
	if trad.CQL == nil {
		return nil, validationError("condicao fora do conjunto suportado")
	}
	plan := &conditionPlan{cql: *trad.CQL}
	for i, tok := range trad.Binds {
		if i >= len(trad.Tipadas) {
			return nil, validationError("bind de condicao sem coluna tipada")
		}
		col := trad.Tipadas[i]
		plain := valorToken(valores, tok)
		av, err := AVPlain(plain)
		if err != nil {
			return nil, err
		}
		nativo, err := Coagir(schema.Columns[col], av)
		if err != nil {
			return nil, err
		}
		plan.binds = append(plan.binds, nativo)
	}
	return plan, nil
}

func avaliaCondAttrs(cond *attrsCondition, valores map[string]interface{}, itemPlain map[string]interface{}) error {
	var ok bool
	var err error
	if cond.kind == "func" {
		v, presente := itemPlain[cond.name]
		existe := presente && v != nil
		ok = existe
		if cond.op == "attribute_not_exists" {
			ok = !existe
		}
	} else {
		ok, err = avaliaPredicadoNativo([]string{cond.name, cond.op, cond.tok}, nil, valores, itemPlain)
		if err != nil {
			return err
		}
	}
	if !ok {
		return conditionalFailed()
	}
	return nil
}

func avaliaCondLocal(plan *conditionPlan, row map[string]interface{}, found bool) error {
	if plan == nil || plan.cql == "" {
		return nil
	}
	if plan.cql == "IF EXISTS" {
		if !found {
			return conditionalFailed()
		}
		return nil
	}
	if plan.cql == "IF NOT EXISTS" {
		if found {
			return conditionalFailed()
		}
		return nil
	}
	if strings.HasSuffix(plan.cql, " = null") {
		col := strings.TrimSuffix(strings.TrimPrefix(plan.cql, "IF "), " = null")
		if found && row[col] != nil {
			return conditionalFailed()
		}
		return nil
	}
	if strings.HasSuffix(plan.cql, " != null") {
		col := strings.TrimSuffix(strings.TrimPrefix(plan.cql, "IF "), " != null")
		if !found || row[col] == nil {
			return conditionalFailed()
		}
		return nil
	}
	// Comparacoes tipadas simples: o bind nativo ja esta coagido no plano.
	partes := strings.Fields(strings.TrimPrefix(plan.cql, "IF "))
	if len(partes) == 3 && partes[2] == "?" && len(plan.binds) > 0 {
		atual := row[partes[0]]
		if !found {
			atual = nil
		}
		if !comparaNativo(atual, plan.binds[0], partes[1]) {
			return conditionalFailed()
		}
		return nil
	}
	return validationError("condicao fora do conjunto suportado")
}

func comparaNativo(atual, alvo interface{}, op string) bool {
	if op == "!=" {
		op = "<>"
	}
	if ta, ok := atual.(time.Time); ok {
		tb, ok2 := alvo.(time.Time)
		if !ok2 {
			return false
		}
		cmp := ta.Compare(tb)
		switch op {
		case "=":
			return cmp == 0
		case "<>":
			return cmp != 0
		case "<":
			return cmp < 0
		case "<=":
			return cmp <= 0
		case ">":
			return cmp > 0
		case ">=":
			return cmp >= 0
		}
	}
	return comparaPlain(atual, alvo, op)
}

// ---------------------------------------------------------------------------
// PutItem
// ---------------------------------------------------------------------------

func NativePutItem(ctx context.Context, sess *gocql.Session, schema *TableSchema, item map[string]interface{}, conditionExpr string, names map[string]string, values map[string]interface{}) error {
	if len(item) == 0 {
		return validationError("Item obrigatorio")
	}
	if err := checkNativeKey(item, schema); err != nil {
		return err
	}
	itemAV, err := avItemFromPlain(item)
	if err != nil {
		return err
	}
	row, err := encodeRowAV(itemAV, schema)
	if err != nil {
		return err
	}
	cond, err := traduzCondicaoNativa(conditionExpr, names, values, schema, "put_item")
	if err != nil {
		return err
	}

	keyBinds, err := keyBinds(item, schema)
	if err != nil {
		return err
	}
	var oldRow map[string]interface{}
	oldFound := false
	if cond.attrsCond != nil {
		oldRow, oldFound, err = selectNativeRow(ctx, sess, schema, item, true)
		if err != nil {
			return err
		}
		oldAV := map[string]interface{}{}
		if oldFound {
			oldAV, err = decodeRowAV(oldRow, schema)
			if err != nil {
				return err
			}
		}
		oldPlain, err := plainItemFromAV(oldAV)
		if err != nil {
			return err
		}
		if err := avaliaCondAttrs(cond.attrsCond, values, oldPlain); err != nil {
			return err
		}
	}

	if cond.attrsCond != nil {
		statement, binds := updatePutStatement(schema, row)
		cas, casBinds := attrsCAS(oldRow, oldFound)
		binds = append(binds, keyBinds...)
		binds = append(binds, casBinds...)
		if err := execLWT(ctx, sess, statement+cas, binds...); err != nil {
			return err
		}
	} else if cond.cql == "IF NOT EXISTS" {
		if err := insertNativeRow(ctx, sess, schema, row, true); err != nil {
			return err
		}
	} else if cond.cql != "" {
		statement, binds := updatePutStatement(schema, row)
		binds = append(binds, keyBinds...)
		binds = append(binds, cond.binds...)
		if err := execLWT(ctx, sess, statement+" "+cond.cql, binds...); err != nil {
			return err
		}
	} else {
		if err := insertNativeRow(ctx, sess, schema, row, false); err != nil {
			return err
		}
	}
	return manterCounterPut(ctx, sess, schema, itemAV)
}

func textoAV(av interface{}) string {
	m, ok := av.(map[string]interface{})
	if !ok {
		return ""
	}
	if s, ok := m["S"].(string); ok {
		return s
	}
	return ""
}

func numeroAV(av interface{}) (int64, bool) {
	m, ok := av.(map[string]interface{})
	if !ok {
		return 0, false
	}
	s, ok := m["N"].(string)
	if !ok {
		return 0, false
	}
	f, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return 0, false
	}
	return int64(f), true
}

func counterNomeCampaign(itemAV map[string]interface{}) string {
	return textoAV(itemAV["user_email"]) + ":" + textoAV(itemAV["campaign_id"])
}

func execCounter(ctx context.Context, sess *gocql.Session, keyspace, op, scope, name string, n int64) error {
	if op == "delete" {
		return consistencia(sess, "escrita", fmt.Sprintf("DELETE FROM %s.engagerise_counters WHERE counter_scope = ? AND counter_name = ?", keyspace), scope, name).WithContext(ctx).Exec()
	}
	return consistencia(sess, "escrita", fmt.Sprintf("UPDATE %s.engagerise_counters SET value = value + ? WHERE counter_scope = ? AND counter_name = ?", keyspace), n, scope, name).WithContext(ctx).Exec()
}

// manterCounterPut espelha operacoes_counter + a substituicao total do put em
// engagerise_campaigns: delete antes de somar; sem o atributo, so o delete.
func manterCounterPut(ctx context.Context, sess *gocql.Session, schema *TableSchema, itemAV map[string]interface{}) error {
	if schema.Table != "engagerise_campaigns" {
		return nil
	}
	nome := counterNomeCampaign(itemAV)
	av, presente := itemAV["realtime_config_version"]
	if err := execCounter(ctx, sess, schema.Keyspace, "delete", "realtime_config_version", nome, 0); err != nil {
		return err
	}
	if !presente {
		return nil
	}
	if _, isNull := av.(map[string]interface{})["NULL"]; isNull {
		return nil
	}
	n, ok := numeroAV(av)
	if !ok {
		return validationError("realtime_config_version nao numerico")
	}
	return execCounter(ctx, sess, schema.Keyspace, "update", "realtime_config_version", nome, n)
}

// ---------------------------------------------------------------------------
// UpdateExpression: _parse_update da fachada (nao a recusa add_misturado do
// tradutor minimo — a fachada particiona esse caso real do codebase).
// ---------------------------------------------------------------------------

type updateOp struct {
	kind  string // set | remove | add
	name  string
	mode  string // val | ine | inc
	sign  string
	token string
}

func parseUpdateNativo(expressao string, nomes map[string]string) ([]updateOp, error) {
	if strings.TrimSpace(expressao) == "" {
		return nil, validationError("UpdateExpression vazia")
	}
	toks, err := tokensExpressao(expressao)
	if err != nil {
		return nil, erroExpressao(err)
	}
	ops := []updateOp{}
	modo := ""
	for i := 0; i < len(toks); {
		t := toks[i]
		if t == "SET" || t == "REMOVE" || t == "ADD" || t == "DELETE" {
			modo = t
			i++
			continue
		}
		if modo == "" {
			return nil, validationError("UpdateExpression sem verbo inicial")
		}
		if t == "," {
			i++
			continue
		}
		switch modo {
		case "SET":
			nome, err := resolverToken(t, nomes)
			if err != nil {
				return nil, erroExpressao(err)
			}
			if i+2 >= len(toks) || toks[i+1] != "=" {
				return nil, validationError("SET mal formada em " + t)
			}
			rhs := toks[i+2]
			if rhs == "if_not_exists" {
				if i+7 >= len(toks) || toks[i+3] != "(" || toks[i+5] != "," || toks[i+7] != ")" {
					return nil, validationError("if_not_exists mal formada")
				}
				mesmo, err := resolverToken(toks[i+4], nomes)
				if err != nil {
					return nil, erroExpressao(err)
				}
				if mesmo != nome {
					return nil, validationError("if_not_exists mal formada")
				}
				ops = append(ops, updateOp{kind: "set", name: nome, mode: "ine", token: toks[i+6]})
				i += 8
			} else if resolvido, _ := resolverToken(rhs, nomes); resolvido == nome && !strings.HasPrefix(rhs, ":") {
				if i+4 >= len(toks) || (toks[i+3] != "+" && toks[i+3] != "-") {
					return nil, validationError("incremento mal formado")
				}
				ops = append(ops, updateOp{kind: "set", name: nome, mode: "inc", sign: toks[i+3], token: toks[i+4]})
				i += 5
			} else {
				ops = append(ops, updateOp{kind: "set", name: nome, mode: "val", token: rhs})
				i += 3
			}
		case "REMOVE":
			nome, err := resolverToken(t, nomes)
			if err != nil {
				return nil, erroExpressao(err)
			}
			ops = append(ops, updateOp{kind: "remove", name: nome})
			i++
		case "ADD":
			nome, err := resolverToken(t, nomes)
			if err != nil {
				return nil, erroExpressao(err)
			}
			if i+1 >= len(toks) {
				return nil, validationError("ADD exige nome e valor")
			}
			ops = append(ops, updateOp{kind: "add", name: nome, token: toks[i+1]})
			i += 2
		default:
			return nil, validationError("verbo DELETE nao suportado")
		}
	}
	if len(ops) == 0 {
		return nil, validationError("UpdateExpression vazia")
	}
	return ops, nil
}

func numeroPlain(v interface{}) (*big.Rat, error) {
	r, ok := numeroRat(v)
	if !ok {
		return nil, validationError("incremento nao numerico")
	}
	return r, nil
}

func formatoNumeroPython(r *big.Rat) string {
	if r.IsInt() {
		return r.Num().String()
	}
	s := r.FloatString(30)
	s = strings.TrimRight(s, "0")
	s = strings.TrimSuffix(s, ".")
	return s
}

func somaNumeros(base, delta interface{}, signo string) (string, error) {
	rb, err := numeroPlain(base)
	if err != nil {
		return "", err
	}
	rd, err := numeroPlain(delta)
	if err != nil {
		return "", err
	}
	if signo == "-" {
		rd = new(big.Rat).Neg(rd)
	}
	return formatoNumeroPython(new(big.Rat).Add(rb, rd)), nil
}

func plainDoAVSeExistir(itemAV map[string]interface{}, nome string) interface{} {
	raw, ok := itemAV[nome]
	if !ok {
		return nil
	}
	av, ok := raw.(map[string]interface{})
	if !ok {
		return nil
	}
	if _, isNull := av["NULL"]; isNull {
		return nil
	}
	plain, err := PlainDeAV(av)
	if err != nil {
		return nil
	}
	return plain
}

func addAttrsNativo(oldAV map[string]interface{}, nome string, val interface{}) (map[string]interface{}, error) {
	base := plainDoAVSeExistir(oldAV, nome)
	if base == nil {
		base = json.Number("0")
	}
	if rb, ok := numeroRat(base); ok {
		if rd, ok2 := numeroRat(val); ok2 {
			return map[string]interface{}{"N": formatoNumeroPython(new(big.Rat).Add(rb, rd))}, nil
		}
	}
	// ADD de conjunto: no envelope JSON sets chegam como listas; a uniao e
	// deduplicada e ordenada, a forma deterministica equivalente ao set Python.
	av, err := AVPlain(val)
	if err != nil {
		return nil, err
	}
	tag, raw, err := tagValue(av)
	if err != nil {
		return nil, err
	}
	if tag != "SS" && tag != "NS" && tag != "L" {
		return nil, validationError("ADD nao numerico exige conjunto/lista")
	}
	existentes := map[string]bool{}
	out := []interface{}{}
	if lista, ok := base.([]interface{}); ok {
		for _, elem := range lista {
			marca := fmt.Sprint(elem)
			if !existentes[marca] {
				existentes[marca] = true
				out = append(out, elem)
			}
		}
	}
	if arr, ok := raw.([]interface{}); ok {
		for _, elem := range arr {
			marca := fmt.Sprint(elem)
			if !existentes[marca] {
				existentes[marca] = true
				out = append(out, elem)
			}
		}
	}
	return AVPlain(out)
}

func copyAVItem(in map[string]interface{}) map[string]interface{} {
	out := make(map[string]interface{}, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

func keyItemAV(key map[string]interface{}, schema *TableSchema) (map[string]interface{}, error) {
	out := map[string]interface{}{}
	for _, col := range keyColumns(schema) {
		av, err := AVPlain(key[col])
		if err != nil {
			return nil, err
		}
		out[col] = av
	}
	return out, nil
}

// NativeUpdateItem aplica SET/REMOVE/ADD com leitura-antes-de-escrita
// obrigatoria e devolve Attributes conforme ReturnValues.
func NativeUpdateItem(ctx context.Context, sess *gocql.Session, schema *TableSchema, key map[string]interface{}, updateExpr, conditionExpr string, names map[string]string, values map[string]interface{}, returnValues string) (map[string]interface{}, error) {
	if len(key) == 0 || strings.TrimSpace(updateExpr) == "" {
		return nil, validationError("Key e UpdateExpression obrigatorios")
	}
	if err := checkNativeKey(key, schema); err != nil {
		return nil, err
	}
	ops, err := parseUpdateNativo(updateExpr, names)
	if err != nil {
		return nil, err
	}
	keySet := map[string]bool{}
	for _, col := range keyColumns(schema) {
		keySet[col] = true
	}
	typed := schema.TypedColumns()
	for _, op := range ops {
		if (op.kind == "set" || op.kind == "remove") && keySet[op.name] {
			return nil, validationError(strings.ToUpper(op.kind) + " de coluna de chave: " + op.name)
		}
	}
	cond, err := traduzCondicaoNativa(conditionExpr, names, values, schema, "update_item")
	if err != nil {
		return nil, err
	}
	if schema.Table == "engagerise_counters" {
		return nativeUpdateCounter(ctx, sess, schema, key, ops, values, returnValues)
	}

	// Leitura-antes-de-escrita obrigatoria; a consistencia condicional e
	// LocalQuorum como no contrato cql_session.
	row, found, err := selectNativeRow(ctx, sess, schema, key, true)
	if err != nil {
		return nil, err
	}
	var oldAV map[string]interface{}
	if found {
		oldAV, err = decodeRowAV(row, schema)
		if err != nil {
			return nil, err
		}
	} else {
		oldAV, err = keyItemAV(key, schema)
		if err != nil {
			return nil, err
		}
	}
	oldPlain, err := plainItemFromAV(oldAV)
	if err != nil {
		return nil, err
	}
	if cond.attrsCond != nil {
		if err := avaliaCondAttrs(cond.attrsCond, values, oldPlain); err != nil {
			return nil, err
		}
	}

	newAV := copyAVItem(oldAV)
	sets := []string{}
	params := []interface{}{}
	attrsTouched := false
	type counterOp struct {
		n int64
	}
	counterOps := []counterOp{}

	for _, op := range ops {
		_, isTyped := typed[op.name]
		switch op.kind {
		case "set":
			switch op.mode {
			case "ine":
				val := valorToken(values, op.token)
				if isTyped {
					if !found || row[op.name] == nil {
						av, err := AVPlain(val)
						if err != nil {
							return nil, err
						}
						nativo, err := Coagir(typed[op.name], av)
						if err != nil {
							return nil, err
						}
						sets = append(sets, op.name+" = ?")
						params = append(params, nativo)
						newAV[op.name] = av
					}
				} else if _, existe := newAV[op.name]; !existe || plainDoAVSeExistir(newAV, op.name) == nil {
					av, err := AVPlain(val)
					if err != nil {
						return nil, err
					}
					newAV[op.name] = av
					attrsTouched = true
				}
			case "inc":
				val := valorToken(values, op.token)
				base := plainDoAVSeExistir(oldAV, op.name)
				if base == nil {
					base = json.Number("0")
				}
				novo, err := somaNumeros(base, val, op.sign)
				if err != nil {
					return nil, validationError("incremento nao numerico em " + op.name)
				}
				av := map[string]interface{}{"N": novo}
				newAV[op.name] = av
				if isTyped {
					nativo, err := Coagir(typed[op.name], av)
					if err != nil {
						return nil, err
					}
					sets = append(sets, op.name+" = ?")
					params = append(params, nativo)
				} else {
					attrsTouched = true
				}
			default:
				val := valorToken(values, op.token)
				av, err := AVPlain(val)
				if err != nil {
					return nil, err
				}
				newAV[op.name] = av
				if isTyped {
					nativo, err := Coagir(typed[op.name], av)
					if err != nil {
						return nil, err
					}
					sets = append(sets, op.name+" = ?")
					params = append(params, nativo)
				} else {
					attrsTouched = true
				}
			}
		case "remove":
			delete(newAV, op.name)
			if isTyped {
				sets = append(sets, op.name+" = null")
			} else {
				attrsTouched = true
			}
		case "add":
			val := valorToken(values, op.token)
			if schema.Table == "engagerise_campaigns" && op.name == "realtime_config_version" {
				n, err := numeroPlain(val)
				if err != nil {
					return nil, err
				}
				if !n.IsInt() {
					return nil, validationError("counter exige inteiro")
				}
				iv, exact := n.Num().Int64(), true
				if !exact {
					return nil, validationError("counter fora de int64")
				}
				counterOps = append(counterOps, counterOp{n: iv})
				newAV[op.name], _ = AVPlain(val)
				continue
			}
			if isTyped {
				return nil, validationError("ADD nao suportado em coluna tipada: " + op.name)
			}
			novo, err := addAttrsNativo(oldAV, op.name, val)
			if err != nil {
				return nil, err
			}
			newAV[op.name] = novo
			attrsTouched = true
		}
	}

	if attrsTouched {
		if _, ok := schema.Columns["attrs"]; !ok {
			return nil, validationError(schema.Table + " nao tem blob attrs")
		}
		blobAttrs := map[string]interface{}{}
		for name, av := range newAV {
			if _, isTyped := typed[name]; !isTyped {
				blobAttrs[name] = av
			}
		}
		blob, err := BlobDumps(blobAttrs)
		if err != nil {
			return nil, err
		}
		sets = append(sets, "attrs = ?")
		params = append(params, blob)
	}

	if len(sets) > 0 {
		keyVals, err := keyBinds(key, schema)
		if err != nil {
			return nil, err
		}
		paramsFull := append(append([]interface{}{}, params...), keyVals...)
		statement := fmt.Sprintf("UPDATE %s SET %s WHERE %s", tableRef(schema), strings.Join(sets, ", "), whereKey(schema))
		lwt := false
		if cond.cql != "" {
			statement += " " + cond.cql
			paramsFull = append(paramsFull, cond.binds...)
			lwt = true
		} else if cond.attrsCond != nil {
			cas, casBinds := attrsCAS(row, found)
			statement += cas
			paramsFull = append(paramsFull, casBinds...)
			lwt = true
		}
		if lwt {
			if err := execLWT(ctx, sess, statement, paramsFull...); err != nil {
				return nil, err
			}
		} else if err := consistencia(sess, "escrita", statement, paramsFull...).WithContext(ctx).Exec(); err != nil {
			return nil, err
		}
	} else if cond.cql != "" {
		if err := avaliaCondLocal(cond, row, found); err != nil {
			return nil, err
		}
	}

	for _, op := range counterOps {
		if err := execCounter(ctx, sess, schema.Keyspace, "update", "realtime_config_version", counterNomeCampaign(keyItemAVMust(key)), op.n); err != nil {
			return nil, err
		}
	}

	rv := strings.ToUpper(returnValues)
	if rv == "" {
		rv = "NONE"
	}
	switch rv {
	case "ALL_NEW":
		return plainItemFromAV(newAV)
	case "ALL_OLD":
		return oldPlain, nil
	case "UPDATED_NEW":
		touched := map[string]interface{}{}
		for _, op := range ops {
			if raw, ok := newAV[op.name]; ok {
				av, ok := raw.(map[string]interface{})
				if !ok {
					return nil, fmt.Errorf("%w: AttributeValue esperado", ErrTipoDesconhecido)
				}
				plain, err := PlainDeAV(av)
				if err != nil {
					return nil, err
				}
				touched[op.name] = plain
			}
		}
		return touched, nil
	default:
		return nil, nil
	}
}

func keyItemAVMust(key map[string]interface{}) map[string]interface{} {
	out := map[string]interface{}{}
	for k, v := range key {
		av, err := AVPlain(v)
		if err == nil {
			out[k] = av
		}
	}
	return out
}

func readCounterValue(ctx context.Context, sess *gocql.Session, schema *TableSchema, key map[string]interface{}) (int64, bool, error) {
	binds, err := keyBinds(key, schema)
	if err != nil {
		return 0, false, err
	}
	row := map[string]interface{}{}
	statement := fmt.Sprintf("SELECT value FROM %s WHERE %s", tableRef(schema), whereKey(schema))
	err = consistencia(sess, "leitura_condicional", statement, binds...).WithContext(ctx).MapScan(row)
	if err == gocql.ErrNotFound {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, err
	}
	switch v := row["value"].(type) {
	case int64:
		return v, true, nil
	case int:
		return int64(v), true, nil
	case int32:
		return int64(v), true, nil
	default:
		return 0, true, fmt.Errorf("counter value inesperado %T", row["value"])
	}
}

// nativeUpdateCounter e o caminho TabelaCounter da Traducao: ADD value vira
// UPDATE counter nativo (`value = value + ?`), nunca merge/re-encode. LWT ja
// foi recusado pelo tradutor de condicao (`lwt_em_counter`). A leitura previa
// mantem a disciplina read-before-write da fatia e sustenta ALL_OLD; o write
// counter em si e atomico por coluna no Cassandra.
func nativeUpdateCounter(ctx context.Context, sess *gocql.Session, schema *TableSchema, key map[string]interface{}, ops []updateOp, values map[string]interface{}, returnValues string) (map[string]interface{}, error) {
	delta := int64(0)
	for _, op := range ops {
		if op.kind != "add" || op.name != "value" {
			return nil, validationError("engagerise_counters aceita somente ADD value")
		}
		r, err := numeroPlain(valorToken(values, op.token))
		if err != nil {
			return nil, err
		}
		if !r.IsInt() {
			return nil, validationError("counter exige inteiro")
		}
		delta += r.Num().Int64()
	}
	old, oldFound, err := readCounterValue(ctx, sess, schema, key)
	if err != nil {
		return nil, err
	}
	binds, err := keyBinds(key, schema)
	if err != nil {
		return nil, err
	}
	params := append([]interface{}{delta}, binds...)
	statement := fmt.Sprintf("UPDATE %s SET value = value + ? WHERE %s", tableRef(schema), whereKey(schema))
	if err := consistencia(sess, "escrita", statement, params...).WithContext(ctx).Exec(); err != nil {
		return nil, err
	}
	rv := strings.ToUpper(returnValues)
	if rv == "" || rv == "NONE" {
		return nil, nil
	}
	if rv == "ALL_OLD" {
		if !oldFound {
			return map[string]interface{}{}, nil
		}
		out := map[string]interface{}{"value": old}
		for _, col := range keyColumns(schema) {
			out[col] = key[col]
		}
		return out, nil
	}
	newValue, _, err := readCounterValue(ctx, sess, schema, key)
	if err != nil {
		return nil, err
	}
	out := map[string]interface{}{"value": newValue}
	if rv == "ALL_NEW" {
		for _, col := range keyColumns(schema) {
			out[col] = key[col]
		}
		return out, nil
	}
	if rv == "UPDATED_NEW" {
		return out, nil
	}
	return nil, nil
}

// ---------------------------------------------------------------------------
// DeleteItem
// ---------------------------------------------------------------------------

func NativeDeleteItem(ctx context.Context, sess *gocql.Session, schema *TableSchema, key map[string]interface{}, conditionExpr string, names map[string]string, values map[string]interface{}, returnValues string) (map[string]interface{}, error) {
	if len(key) == 0 {
		return nil, validationError("Key obrigatorio")
	}
	if err := checkNativeKey(key, schema); err != nil {
		return nil, err
	}
	cond, err := traduzCondicaoNativa(conditionExpr, names, values, schema, "update_item")
	if err != nil {
		return nil, err
	}
	wantOld := strings.EqualFold(returnValues, "ALL_OLD")
	needRead := cond.attrsCond != nil || wantOld
	var row map[string]interface{}
	found := false
	if needRead {
		row, found, err = selectNativeRow(ctx, sess, schema, key, cond.attrsCond != nil)
		if err != nil {
			return nil, err
		}
	}
	oldPlain := map[string]interface{}{}
	if found {
		oldAV, err := decodeRowAV(row, schema)
		if err != nil {
			return nil, err
		}
		oldPlain, err = plainItemFromAV(oldAV)
		if err != nil {
			return nil, err
		}
	}
	if cond.attrsCond != nil {
		if err := avaliaCondAttrs(cond.attrsCond, values, oldPlain); err != nil {
			return nil, err
		}
	}
	binds, err := keyBinds(key, schema)
	if err != nil {
		return nil, err
	}
	statement := fmt.Sprintf("DELETE FROM %s WHERE %s", tableRef(schema), whereKey(schema))
	lwt := false
	if cond.cql != "" {
		statement += " " + cond.cql
		binds = append(binds, cond.binds...)
		lwt = true
	} else if cond.attrsCond != nil {
		cas, casBinds := attrsCAS(row, found)
		statement += cas
		binds = append(binds, casBinds...)
		lwt = true
	}
	if lwt {
		if err := execLWT(ctx, sess, statement, binds...); err != nil {
			return nil, err
		}
	} else if err := consistencia(sess, "escrita", statement, binds...).WithContext(ctx).Exec(); err != nil {
		return nil, err
	}
	if schema.Table == "engagerise_campaigns" {
		if err := execCounter(ctx, sess, schema.Keyspace, "delete", "realtime_config_version", counterNomeCampaign(keyItemAVMust(key)), 0); err != nil {
			return nil, err
		}
	}
	if wantOld && found {
		return oldPlain, nil
	}
	return nil, nil
}

// ---------------------------------------------------------------------------
// Query
// ---------------------------------------------------------------------------

// NativeQueryResultCQL e o resultado nativo de query com os contadores
// boto3-shaped. Count e pos-filtro; ScannedCount e pre-filtro.
type NativeQueryResultCQL struct {
	Items            []map[string]interface{}
	LastEvaluatedKey map[string]interface{}
	Count            int
	ScannedCount     int
}

func keyExpressionFromParts(pkField string, pkValue interface{}, skField, skCondition string) (string, map[string]interface{}, error) {
	if pkField == "" {
		return "", nil, validationError("KeyConditionExpression obrigatoria")
	}
	expr := pkField + " = :__oc_pk"
	values := map[string]interface{}{":__oc_pk": pkValue}
	if skField != "" && skCondition != "" {
		switch skCondition {
		case "begins_with":
			expr += " AND begins_with(" + skField + ", :__oc_sk)"
		case "=", "<", "<=", ">", ">=":
			expr += " AND " + skField + " " + skCondition + " :__oc_sk"
		default:
			return "", nil, validationError("unsupported sk_condition: " + skCondition)
		}
		values[":__oc_sk"] = nil // preenchido pelo chamador com o EAV original
	}
	return expr, values, nil
}

func mergeValues(base, overlay map[string]interface{}) map[string]interface{} {
	out := make(map[string]interface{}, len(base)+len(overlay))
	for k, v := range base {
		out[k] = v
	}
	for k, v := range overlay {
		out[k] = v
	}
	return out
}

func bindsChaveNativos(schema *TableSchema, expressao string, valores map[string]interface{}) ([]interface{}, error) {
	partes, err := partesChave(expressao, nil)
	if err != nil {
		return nil, erroExpressao(err)
	}
	binds := []interface{}{}
	for _, parte := range partes {
		val := valorToken(valores, parte.valor)
		if parte.op == "begins_with" {
			par := [2]interface{}{val, sucessorPython(fmt.Sprint(val))}
			for _, item := range par {
				av, err := AVPlain(item)
				if err != nil {
					return nil, err
				}
				nativo, err := Coagir(schema.Columns[parte.nome], av)
				if err != nil {
					return nil, err
				}
				binds = append(binds, nativo)
			}
			continue
		}
		av, err := AVPlain(val)
		if err != nil {
			return nil, err
		}
		nativo, err := Coagir(schema.Columns[parte.nome], av)
		if err != nil {
			return nil, err
		}
		binds = append(binds, nativo)
	}
	return binds, nil
}

func compareKeyValues(a, b interface{}) int {
	if ta, ok := a.(time.Time); ok {
		if tb, ok := b.(time.Time); ok {
			return ta.Compare(tb)
		}
	}
	if ra, ok := numeroRat(a); ok {
		if rb, ok := numeroRat(b); ok {
			return ra.Cmp(rb)
		}
	}
	as, bs := fmt.Sprint(a), fmt.Sprint(b)
	if as < bs {
		return -1
	}
	if as > bs {
		return 1
	}
	return 0
}

func depoisDaChaveNativo(row map[string]interface{}, keyCols []string, eskNat map[string]interface{}) bool {
	for _, col := range keyCols {
		vEsk, ok := eskNat[col]
		if !ok {
			continue
		}
		vRow := row[col]
		if vRow == nil || vEsk == nil {
			if vRow == nil && vEsk == nil {
				continue
			}
			return vEsk == nil
		}
		if cmp := compareKeyValues(vRow, vEsk); cmp != 0 {
			return cmp > 0
		}
	}
	return false
}

func plainKeyFromRow(row map[string]interface{}, schema *TableSchema) (map[string]interface{}, error) {
	out := map[string]interface{}{}
	for _, col := range keyColumns(schema) {
		plain, err := PlainCol(col, schema.Columns[col], row[col])
		if err != nil {
			return nil, err
		}
		out[col] = plain
	}
	return out, nil
}

func eskNativo(schema *TableSchema, esk map[string]interface{}) (map[string]interface{}, error) {
	out := map[string]interface{}{}
	for col, plain := range esk {
		tipo, ok := schema.Columns[col]
		if !ok {
			continue
		}
		av, err := AVPlain(plain)
		if err != nil {
			return nil, err
		}
		nativo, err := Coagir(tipo, av)
		if err != nil {
			return nil, err
		}
		out[col] = nativo
	}
	return out, nil
}

func projetarNativo(item map[string]interface{}, projecao string, nomes map[string]string) (map[string]interface{}, error) {
	if strings.TrimSpace(projecao) == "" {
		return item, nil
	}
	cols := map[string]bool{}
	for _, parte := range strings.Split(projecao, ",") {
		tok := strings.TrimSpace(parte)
		if tok == "" {
			continue
		}
		resolvido, err := resolverToken(tok, nomes)
		if err != nil {
			return nil, erroExpressao(err)
		}
		cols[resolvido] = true
	}
	out := map[string]interface{}{}
	for k, v := range item {
		if cols[k] {
			out[k] = v
		}
	}
	return out, nil
}

// NativeQuery executa query single-partition sobre CQL. Como a fachada, o
// fetch acontece antes do filtro e o Limit e aplicado pos-filtro; o cursor e
// keyset na clustering. ScanIndexForward=false usa ORDER BY ... DESC quando ha
// clustering (a fachada nao inverte client-side).
func NativeQuery(ctx context.Context, sess *gocql.Session, schema *TableSchema, pkField string, pkValue interface{}, skField, skCondition, indexName, filterExpr string, names map[string]string, values map[string]interface{}, limit int, startKey map[string]interface{}, scanForward, consistentRead bool) (*NativeQueryResultCQL, error) {
	if indexName != "" {
		return nil, validationError("indice desconhecido para " + schema.Table + ": " + indexName)
	}
	keyExpr, generated, err := keyExpressionFromParts(pkField, pkValue, skField, skCondition)
	if err != nil {
		return nil, err
	}
	mergedValues := mergeValues(generated, values)
	if skField != "" && skCondition != "" {
		if v, ok := values[":skval"]; ok {
			mergedValues[":__oc_sk"] = v
		} else if v, ok := values[":sk"]; ok {
			mergedValues[":__oc_sk"] = v
		} else if len(values) == 1 {
			for _, v := range values {
				mergedValues[":__oc_sk"] = v
			}
		}
	}
	trad, err := TraduzirChave(keyExpr, nil, schema.Table)
	if err != nil {
		return nil, erroExpressao(err)
	}
	if trad.CQL == nil {
		return nil, validationError("KeyConditionExpression obrigatoria")
	}
	binds, err := bindsChaveNativos(schema, keyExpr, mergedValues)
	if err != nil {
		return nil, err
	}
	ordem := ""
	if !scanForward && schema.HasClustering {
		ordem = " ORDER BY " + schema.ClusteringKey.Name + " DESC"
	}
	cols := schema.SortedColumnNames()
	statement := fmt.Sprintf("SELECT %s FROM %s %s%s", strings.Join(cols, ", "), tableRef(schema), *trad.CQL, ordem)
	operacao := "leitura"
	if consistentRead {
		operacao = "leitura_condicional"
	}
	iter := consistencia(sess, operacao, statement, binds...).WithContext(ctx).Iter()
	rows := []map[string]interface{}{}
	for {
		row := map[string]interface{}{}
		if !iter.MapScan(row) {
			break
		}
		rows = append(rows, row)
	}
	if err := iter.Close(); err != nil {
		return nil, err
	}
	if len(startKey) > 0 {
		eskNat, err := eskNativo(schema, startKey)
		if err != nil {
			return nil, err
		}
		filtradas := []map[string]interface{}{}
		for _, row := range rows {
			if depoisDaChaveNativo(row, keyColumns(schema), eskNat) {
				filtradas = append(filtradas, row)
			}
		}
		rows = filtradas
	}

	out := []map[string]interface{}{}
	scanned := 0
	var lastKey map[string]interface{}
	esgotado := true
	for _, row := range rows {
		scanned++
		rkey, err := plainKeyFromRow(row, schema)
		if err != nil {
			return nil, err
		}
		lastKey = rkey
		itemAV, err := decodeRowAV(row, schema)
		if err != nil {
			return nil, err
		}
		item, err := plainItemFromAV(itemAV)
		if err != nil {
			return nil, err
		}
		ok, err := avaliaFiltroNativo(filterExpr, names, values, item)
		if err != nil {
			return nil, err
		}
		if !ok {
			continue
		}
		out = append(out, item)
		if limit > 0 && len(out) >= limit {
			esgotado = false
			break
		}
	}
	if err := mergeCountersNative(ctx, sess, schema, out); err != nil {
		return nil, err
	}
	result := &NativeQueryResultCQL{Items: out, Count: len(out), ScannedCount: scanned}
	if !esgotado && lastKey != nil {
		result.LastEvaluatedKey = lastKey
	}
	return result, nil
}

func mergeCountersNative(ctx context.Context, sess *gocql.Session, schema *TableSchema, items []map[string]interface{}) error {
	if schema.Table != "engagerise_campaigns" || len(items) == 0 {
		return nil
	}
	nomes := []string{}
	for _, item := range items {
		if user, ok1 := item["user_email"].(string); ok1 {
			if campaign, ok2 := item["campaign_id"].(string); ok2 {
				nomes = append(nomes, user+":"+campaign)
			}
		}
	}
	if len(nomes) == 0 {
		return nil
	}
	marks := make([]string, len(nomes))
	args := make([]interface{}, 0, len(nomes)+1)
	args = append(args, "realtime_config_version")
	for i, nome := range nomes {
		marks[i] = "?"
		args = append(args, nome)
	}
	statement := fmt.Sprintf("SELECT counter_name, value FROM %s.engagerise_counters WHERE counter_scope = ? AND counter_name IN (%s)", schema.Keyspace, strings.Join(marks, ", "))
	iter := consistencia(sess, "leitura", statement, args...).WithContext(ctx).Iter()
	valores := map[string]int64{}
	var nome string
	var valor int64
	for iter.Scan(&nome, &valor) {
		valores[nome] = valor
	}
	if err := iter.Close(); err != nil {
		return err
	}
	for _, item := range items {
		user, _ := item["user_email"].(string)
		campaign, _ := item["campaign_id"].(string)
		if v, ok := valores[user+":"+campaign]; ok {
			item["realtime_config_version"] = v
		}
	}
	return nil
}
