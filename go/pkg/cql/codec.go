package cql

// Codec lossless entre AttributeValue (mapa shaped, formato do bridge) e a
// representacao de linha CQL, espelhando byte-a-byte
// backend/db/cql_codec.py (Python ratificado em producao — Go e Python leem
// as MESMAS tabelas, entao o blob precisa ser byte-identico).
//
// Formas canonicas do item em Go (map[string]interface{} shaped AttributeValue):
//
//	{"S": string}  {"N": string}  {"B": []byte}  {"BOOL": bool}  {"NULL": true}
//	{"SS": []string}  {"NS": []string}  {"BS": [][]byte}
//	{"L": []interface{} de AttributeValue}  {"M": map[string]interface{} de AttributeValue}
//
// Divergencias de encoding medidas entre Python e Go, conformadas ao Python:
//  1. Python json.dumps usa ensure_ascii=True: todo rune fora de 0x20..0x7e
//     sai como XXXX (hex minusculo), com par surrogate para runes > U+FFFF.
//     Go json.Marshal emite UTF-8 cru — por isso este arquivo tem encoder
//     proprio, nao usa encoding/json para serializar.
//  2. Python NAO escapa '<' '>' '&'; Go escapa por padrao (\u003c etc).
//  3. Python sort_keys=True ordena as chaves recursivamente (inclusive as
//     chaves internas de M); os separators sao compactos (',', ':') — igual
//     ao padrao compacto de Go.
//  4. Sets SS/NS/BS NAO sao canonicalizados pelo Python: a ordem dada pelo
//     chamador e preservada no blob. Go replica exatamente.
//
// Modulo puro: sem I/O, sem rede, sem Cassandra.

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
)

// ErrTipoDesconhecido e retornado quando um AttributeValue carrega um tag
// fora dos 10 conhecidos. A mensagem contem o codigo estavel
// "tipo_desconhecido".
var ErrTipoDesconhecido = errors.New("tipo_desconhecido")

// pyJSONString escreve s entre aspas com o escaping exato de
// json.dumps(ensure_ascii=True) do Python: aspas/barra invertida escapadas,
// \b \f \n \r \t curtos, todo o resto fora de 0x20..0x7e como XXXX
// minusculo (par surrogate acima de U+FFFF).
func pyJSONString(sb *strings.Builder, s string) {
	const hexdig = "0123456789abcdef"
	sb.WriteByte('"')
	for _, r := range s {
		switch r {
		case '"':
			sb.WriteByte('\\')
			sb.WriteByte('"')
		case '\\':
			sb.WriteByte('\\')
			sb.WriteByte('\\')
		case '\b':
			sb.WriteString(`\b`)
		case '\f':
			sb.WriteString(`\f`)
		case '\n':
			sb.WriteString(`\n`)
		case '\r':
			sb.WriteString(`\r`)
		case '\t':
			sb.WriteString(`\t`)
		default:
			if r >= 0x20 && r <= 0x7e {
				sb.WriteRune(r)
			} else if r <= 0xffff {
				sb.WriteString(`\u`)
				for shift := 12; shift >= 0; shift -= 4 {
					sb.WriteByte(hexdig[(r>>uint(shift))&0xf])
				}
			} else {
				// Par surrogate, como o encoder C do Python.
				r2 := r - 0x10000
				hi := 0xd800 + (r2 >> 10)
				lo := 0xdc00 + (r2 & 0x3ff)
				for _, u := range [2]rune{hi, lo} {
					sb.WriteString(`\u`)
					for shift := 12; shift >= 0; shift -= 4 {
						sb.WriteByte(hexdig[(u>>uint(shift))&0xf])
					}
				}
			}
		}
	}
	sb.WriteByte('"')
}

// tagValue extrai o par (tag, valor) de um AttributeValue de um tag so.
func tagValue(av map[string]interface{}) (string, interface{}, error) {
	if len(av) != 1 {
		return "", nil, fmt.Errorf("%w: AttributeValue com %d tags", ErrTipoDesconhecido, len(av))
	}
	for tag, value := range av {
		return tag, value, nil
	}
	return "", nil, fmt.Errorf("%w: AttributeValue vazio", ErrTipoDesconhecido)
}

func asString(v interface{}) (string, error) {
	s, ok := v.(string)
	if !ok {
		return "", fmt.Errorf("%w: esperado string, obtido %T", ErrTipoDesconhecido, v)
	}
	return s, nil
}

func asBytes(v interface{}) ([]byte, error) {
	b, ok := v.([]byte)
	if !ok {
		return nil, fmt.Errorf("%w: esperado []byte, obtido %T", ErrTipoDesconhecido, v)
	}
	return b, nil
}

func asAVMap(v interface{}) (map[string]interface{}, error) {
	m, ok := v.(map[string]interface{})
	if !ok {
		return nil, fmt.Errorf("%w: esperado AttributeValue, obtido %T", ErrTipoDesconhecido, v)
	}
	return m, nil
}

// encodeBlobValue serializa um AttributeValue no formato interno do blob
// (tag preservado, B/BS em base64, L/M recursivos) — blob_value do Python.
func encodeBlobValue(sb *strings.Builder, av map[string]interface{}) error {
	tag, value, err := tagValue(av)
	if err != nil {
		return err
	}
	sb.WriteByte('{')
	pyJSONString(sb, tag)
	sb.WriteByte(':')
	switch tag {
	case "B":
		b, err := asBytes(value)
		if err != nil {
			return err
		}
		pyJSONString(sb, base64.StdEncoding.EncodeToString(b))
	case "BS":
		items, err := asByteSlices(value)
		if err != nil {
			return err
		}
		sb.WriteByte('[')
		for i, b := range items {
			if i > 0 {
				sb.WriteByte(',')
			}
			pyJSONString(sb, base64.StdEncoding.EncodeToString(b))
		}
		sb.WriteByte(']')
	case "L":
		items, err := asAVList(value)
		if err != nil {
			return err
		}
		sb.WriteByte('[')
		for i, item := range items {
			if i > 0 {
				sb.WriteByte(',')
			}
			if err := encodeBlobValue(sb, item); err != nil {
				return err
			}
		}
		sb.WriteByte(']')
	case "M":
		m, err := asAVMapMap(value)
		if err != nil {
			return err
		}
		keys := sortedKeys(m)
		sb.WriteByte('{')
		for i, k := range keys {
			if i > 0 {
				sb.WriteByte(',')
			}
			pyJSONString(sb, k)
			sb.WriteByte(':')
			if err := encodeBlobValue(sb, m[k]); err != nil {
				return err
			}
		}
		sb.WriteByte('}')
	case "S", "N":
		s, err := asString(value)
		if err != nil {
			return err
		}
		pyJSONString(sb, s)
	case "BOOL", "NULL":
		b, ok := value.(bool)
		if !ok {
			return fmt.Errorf("%w: esperado bool em %s, obtido %T", ErrTipoDesconhecido, tag, value)
		}
		if b {
			sb.WriteString("true")
		} else {
			sb.WriteString("false")
		}
	case "SS", "NS":
		items, err := asStringSlice(value)
		if err != nil {
			return err
		}
		sb.WriteByte('[')
		for i, s := range items {
			if i > 0 {
				sb.WriteByte(',')
			}
			pyJSONString(sb, s)
		}
		sb.WriteByte(']')
	default:
		return fmt.Errorf("%w: %q", ErrTipoDesconhecido, tag)
	}
	sb.WriteByte('}')
	return nil
}

func asByteSlices(v interface{}) ([][]byte, error) {
	switch t := v.(type) {
	case [][]byte:
		return t, nil
	case []interface{}:
		out := make([][]byte, len(t))
		for i, item := range t {
			b, err := asBytes(item)
			if err != nil {
				return nil, err
			}
			out[i] = b
		}
		return out, nil
	}
	return nil, fmt.Errorf("%w: esperado [][]byte, obtido %T", ErrTipoDesconhecido, v)
}

func asAVList(v interface{}) ([]map[string]interface{}, error) {
	items, ok := v.([]interface{})
	if !ok {
		return nil, fmt.Errorf("%w: esperado []interface{} em L, obtido %T", ErrTipoDesconhecido, v)
	}
	out := make([]map[string]interface{}, len(items))
	for i, item := range items {
		m, err := asAVMap(item)
		if err != nil {
			return nil, err
		}
		out[i] = m
	}
	return out, nil
}

func asAVMapMap(v interface{}) (map[string]map[string]interface{}, error) {
	m, ok := v.(map[string]interface{})
	if !ok {
		return nil, fmt.Errorf("%w: esperado map em M, obtido %T", ErrTipoDesconhecido, v)
	}
	out := make(map[string]map[string]interface{}, len(m))
	for k, item := range m {
		sub, err := asAVMap(item)
		if err != nil {
			return nil, err
		}
		out[k] = sub
	}
	return out, nil
}

func asStringSlice(v interface{}) ([]string, error) {
	switch t := v.(type) {
	case []string:
		return t, nil
	case []interface{}:
		out := make([]string, len(t))
		for i, item := range t {
			s, err := asString(item)
			if err != nil {
				return nil, err
			}
			out[i] = s
		}
		return out, nil
	}
	return nil, fmt.Errorf("%w: esperado []string, obtido %T", ErrTipoDesconhecido, v)
}

func sortedKeys(m map[string]map[string]interface{}) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// BlobDumps serializa um mapa de atributos (nome -> AttributeValue) no blob
// JSON byte-identico ao blob_dumps do Python (sort_keys recursivo,
// separators compactos, ensure_ascii). O filtro de colunas tipadas fica a
// cargo do chamador, como em Python.
func BlobDumps(attrs map[string]interface{}) (string, error) {
	names := make([]string, 0, len(attrs))
	for name := range attrs {
		names = append(names, name)
	}
	sort.Strings(names)
	var sb strings.Builder
	sb.WriteByte('{')
	for i, name := range names {
		if i > 0 {
			sb.WriteByte(',')
		}
		pyJSONString(&sb, name)
		sb.WriteByte(':')
		av, err := asAVMap(attrs[name])
		if err != nil {
			return "", err
		}
		if err := encodeBlobValue(&sb, av); err != nil {
			return "", err
		}
	}
	sb.WriteByte('}')
	return sb.String(), nil
}

// decodeBlobValue converte o valor JSON decodificado de volta ao
// AttributeValue canonico — attribute_value do Python.
func decodeBlobValue(raw map[string]interface{}) (map[string]interface{}, error) {
	tag, value, err := tagValue(raw)
	if err != nil {
		return nil, err
	}
	switch tag {
	case "B":
		s, err := asString(value)
		if err != nil {
			return nil, err
		}
		b, err := base64.StdEncoding.DecodeString(s)
		if err != nil {
			return nil, fmt.Errorf("base64 invalido em B: %w", err)
		}
		return map[string]interface{}{"B": b}, nil
	case "BS":
		arr, ok := value.([]interface{})
		if !ok {
			return nil, fmt.Errorf("%w: BS nao e array", ErrTipoDesconhecido)
		}
		out := make([][]byte, len(arr))
		for i, item := range arr {
			s, err := asString(item)
			if err != nil {
				return nil, err
			}
			b, err := base64.StdEncoding.DecodeString(s)
			if err != nil {
				return nil, fmt.Errorf("base64 invalido em BS: %w", err)
			}
			out[i] = b
		}
		return map[string]interface{}{"BS": out}, nil
	case "L":
		arr, ok := value.([]interface{})
		if !ok {
			return nil, fmt.Errorf("%w: L nao e array", ErrTipoDesconhecido)
		}
		out := make([]interface{}, len(arr))
		for i, item := range arr {
			m, err := asAVMap(item)
			if err != nil {
				return nil, err
			}
			dec, err := decodeBlobValue(m)
			if err != nil {
				return nil, err
			}
			out[i] = dec
		}
		return map[string]interface{}{"L": out}, nil
	case "M":
		m, ok := value.(map[string]interface{})
		if !ok {
			return nil, fmt.Errorf("%w: M nao e objeto", ErrTipoDesconhecido)
		}
		out := make(map[string]interface{}, len(m))
		for k, item := range m {
			sub, err := asAVMap(item)
			if err != nil {
				return nil, err
			}
			dec, err := decodeBlobValue(sub)
			if err != nil {
				return nil, err
			}
			out[k] = dec
		}
		return map[string]interface{}{"M": out}, nil
	case "S", "N":
		s, err := asString(value)
		if err != nil {
			return nil, err
		}
		return map[string]interface{}{tag: s}, nil
	case "BOOL", "NULL":
		b, ok := value.(bool)
		if !ok {
			return nil, fmt.Errorf("%w: esperado bool em %s", ErrTipoDesconhecido, tag)
		}
		return map[string]interface{}{tag: b}, nil
	case "SS", "NS":
		arr, ok := value.([]interface{})
		if !ok {
			return nil, fmt.Errorf("%w: %s nao e array", ErrTipoDesconhecido, tag)
		}
		out := make([]string, len(arr))
		for i, item := range arr {
			s, err := asString(item)
			if err != nil {
				return nil, err
			}
			out[i] = s
		}
		return map[string]interface{}{tag: out}, nil
	default:
		return nil, fmt.Errorf("%w: %q", ErrTipoDesconhecido, tag)
	}
}

// BlobLoads e o inverso exato de BlobDumps — blob_loads do Python.
func BlobLoads(blob string) (map[string]interface{}, error) {
	var raw map[string]interface{}
	dec := json.NewDecoder(strings.NewReader(blob))
	if err := dec.Decode(&raw); err != nil {
		return nil, fmt.Errorf("blob JSON invalido: %w", err)
	}
	item := make(map[string]interface{}, len(raw))
	for name, rv := range raw {
		m, err := asAVMap(rv)
		if err != nil {
			return nil, err
		}
		av, err := decodeBlobValue(m)
		if err != nil {
			return nil, err
		}
		item[name] = av
	}
	return item, nil
}

// PythonValue converte AttributeValue -> valor nativo para coluna tipada,
// espelhando python_value do Python. N permanece string (float perde
// precisao em decimais longos). Sets viram slices ordenados e deduplicados —
// o equivalente deterministico em Go ao frozenset do Python, que tambem
// deduplica e nao tem ordem.
func PythonValue(av map[string]interface{}) (interface{}, error) {
	tag, value, err := tagValue(av)
	if err != nil {
		return nil, err
	}
	switch tag {
	case "NULL":
		return nil, nil
	case "S", "N":
		return asString(value)
	case "B":
		return asBytes(value)
	case "BOOL":
		b, ok := value.(bool)
		if !ok {
			return nil, fmt.Errorf("%w: esperado bool em BOOL", ErrTipoDesconhecido)
		}
		return b, nil
	case "SS", "NS":
		items, err := asStringSlice(value)
		if err != nil {
			return nil, err
		}
		return dedupeSortedStrings(items), nil
	case "BS":
		items, err := asByteSlices(value)
		if err != nil {
			return nil, err
		}
		return dedupeSortedBytes(items), nil
	case "L":
		items, err := asAVList(value)
		if err != nil {
			return nil, err
		}
		out := make([]interface{}, len(items))
		for i, item := range items {
			v, err := PythonValue(item)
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
			v, err := PythonValue(item)
			if err != nil {
				return nil, err
			}
			out[k] = v
		}
		return out, nil
	default:
		return nil, fmt.Errorf("%w: %q", ErrTipoDesconhecido, tag)
	}
}

func dedupeSortedStrings(items []string) []string {
	seen := make(map[string]struct{}, len(items))
	out := make([]string, 0, len(items))
	for _, s := range items {
		if _, ok := seen[s]; !ok {
			seen[s] = struct{}{}
			out = append(out, s)
		}
	}
	sort.Strings(out)
	return out
}

func dedupeSortedBytes(items [][]byte) [][]byte {
	seen := make(map[string]struct{}, len(items))
	out := make([][]byte, 0, len(items))
	for _, b := range items {
		key := string(b)
		if _, ok := seen[key]; !ok {
			seen[key] = struct{}{}
			out = append(out, b)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		return string(out[i]) < string(out[j])
	})
	return out
}

// AttributeValue e o inverso de PythonValue para os tipos escalares que o
// DDL tipa — _typed_attribute_value do Python: nil -> NULL, bool -> BOOL,
// []byte -> B, string -> S, inteiros -> N decimal, float -> N no formato
// repr do Python (sempre com '.' ou expoente).
func AttributeValue(raw interface{}) (map[string]interface{}, error) {
	switch v := raw.(type) {
	case nil:
		return map[string]interface{}{"NULL": true}, nil
	case bool:
		return map[string]interface{}{"BOOL": v}, nil
	case []byte:
		return map[string]interface{}{"B": v}, nil
	case string:
		return map[string]interface{}{"S": v}, nil
	case int:
		return map[string]interface{}{"N": strconv.Itoa(v)}, nil
	case int8:
		return map[string]interface{}{"N": strconv.FormatInt(int64(v), 10)}, nil
	case int16:
		return map[string]interface{}{"N": strconv.FormatInt(int64(v), 10)}, nil
	case int32:
		return map[string]interface{}{"N": strconv.FormatInt(int64(v), 10)}, nil
	case int64:
		return map[string]interface{}{"N": strconv.FormatInt(v, 10)}, nil
	case uint:
		return map[string]interface{}{"N": strconv.FormatUint(uint64(v), 10)}, nil
	case uint8:
		return map[string]interface{}{"N": strconv.FormatUint(uint64(v), 10)}, nil
	case uint16:
		return map[string]interface{}{"N": strconv.FormatUint(uint64(v), 10)}, nil
	case uint32:
		return map[string]interface{}{"N": strconv.FormatUint(uint64(v), 10)}, nil
	case uint64:
		return map[string]interface{}{"N": strconv.FormatUint(v, 10)}, nil
	case float32:
		return map[string]interface{}{"N": pyFloatRepr(float64(v), 32)}, nil
	case float64:
		return map[string]interface{}{"N": pyFloatRepr(v, 64)}, nil
	default:
		return nil, fmt.Errorf("%w: valor nativo nao suportado em coluna tipada: %T", ErrTipoDesconhecido, raw)
	}
}

// pyFloatRepr aproxima repr(float) do Python: formato mais curto com
// round-trip, sempre com '.' ou expoente (Python jamais emite "1" para 1.0).
func pyFloatRepr(f float64, bits int) string {
	s := strconv.FormatFloat(f, 'g', -1, bits)
	if !strings.ContainsAny(s, ".eE") && !strings.Contains(s, "inf") && !strings.Contains(s, "nan") {
		s += ".0"
	}
	return s
}
