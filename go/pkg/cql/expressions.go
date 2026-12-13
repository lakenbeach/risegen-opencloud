package cql

// Tradutor puro de expressoes DynamoDB -> CQL, portado byte-a-byte de
// backend/db/cql_expressions.py da fachada Python de producao (spec 009,
// T020). Modulo offline: sem driver, sem rede e sem I/O.
//
// A forma publica espelha a dataclass Python Traducao: CQL nil representa o
// None do Python (fragmento residual no blob attrs); Binds carrega os NOMES
// de ExpressionAttributeValues (":x"), nunca valores de dados. Os detalhes
// propositalmente nao-idiomaticos do Python sao preservados porque a fachada
// ratificada e o oraculo: <>, successor lexicografico de begins_with sobre o
// proprio nome do bind, ordem de primeira ocorrencia em Tipadas/EmAttrs e os
// codigos estaveis de recusa.

import (
	"errors"
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"
)

// ErrExpressaoRecusada classifica toda recusa estavel do tradutor. Use
// errors.Is(err, ErrExpressaoRecusada) e errors.As para inspecionar Code.
var ErrExpressaoRecusada = errors.New("expressao_recusada")

var codigosRecusa = map[string]bool{
	"fora_de_escopo":             true,
	"add_misturado":              true,
	"add_fora_de_counter":        true,
	"names_incompleto":           true,
	"operador_invalido":          true,
	"allow_filtering_necessario": true,
	"clustering_descontinuo":     true,
	"lwt_em_counter":             true,
	"tabela_desconhecida":        true,
}

// ExpressaoRecusada e o erro estavel do tradutor. Code e um dos nove codigos
// fechados do Python; Error() reproduz "code" ou "code: detalhe".
type ExpressaoRecusada struct {
	Code    string
	Detalhe string
}

func (e *ExpressaoRecusada) Error() string {
	if e.Detalhe == "" {
		return e.Code
	}
	return e.Code + ": " + e.Detalhe
}

// Is faz errors.Is(err, ErrExpressaoRecusada) reconhecer a recusa sem
// apagar o codigo estavel especifico.
func (e *ExpressaoRecusada) Is(target error) bool {
	return target == ErrExpressaoRecusada
}

func recusarExpressao(code, detalhe string) error {
	if !codigosRecusa[code] {
		panic("codigo de recusa fora da lista fechada: " + code)
	}
	return &ExpressaoRecusada{Code: code, Detalhe: detalhe}
}

// Traducao espelha a dataclass homonima do Python. Atualizacao e um alias
// semantico para o mesmo retorno — no Python traduzir_atualizacao tambem
// devolve Traducao, sem uma estrutura separada.
type Atualizacao = Traducao

type Traducao struct {
	CQL           *string
	Binds         []string
	Tipadas       []string
	EmAttrs       []string
	Verbos        []string
	Condicional   bool
	TabelaCounter bool
}

func novaTraducao(cql *string, binds, tipadas, emAttrs, verbos []string, condicional, counter bool) Traducao {
	return Traducao{
		CQL:           cql,
		Binds:         copiaStrings(binds),
		Tipadas:       copiaStrings(tipadas),
		EmAttrs:       copiaStrings(emAttrs),
		Verbos:        copiaStrings(verbos),
		Condicional:   condicional,
		TabelaCounter: counter,
	}
}

func copiaStrings(in []string) []string {
	out := make([]string, len(in))
	copy(out, in)
	return out
}

func strptr(s string) *string { return &s }

func ordemPrimeiraOcorrencia(nomes []string) []string {
	vistos := make([]string, 0, len(nomes))
	for _, nome := range nomes {
		achou := false
		for _, visto := range vistos {
			if visto == nome {
				achou = true
				break
			}
		}
		if !achou {
			vistos = append(vistos, nome)
		}
	}
	return vistos
}

func lookupTabela(tabela string) (ddlTabela, error) {
	info, ok := ddlCongelado[tabela]
	if !ok {
		return ddlTabela{}, recusarExpressao("tabela_desconhecida", tabela)
	}
	if len(info.Partition) == 0 {
		return ddlTabela{}, recusarExpressao("tabela_desconhecida", tabela)
	}
	return info, nil
}

func colunaExiste(info ddlTabela, nome string) bool {
	for _, coluna := range info.Columns {
		if coluna == nome {
			return true
		}
	}
	return false
}

func indiceClustering(info ddlTabela, nome string) int {
	for i, coluna := range info.Clustering {
		if coluna == nome {
			return i
		}
	}
	return -1
}

// ColunasTipadas devolve o conjunto de colunas declaradas da tabela no DDL
// congelado. O nome replica o Python; assim como la, attrs faz parte do
// conjunto derivado e a separacao blob/coluna ocorre pelos nomes reais.
func ColunasTipadas(tabela string) (map[string]struct{}, error) {
	info, err := lookupTabela(tabela)
	if err != nil {
		return nil, err
	}
	out := make(map[string]struct{}, len(info.Columns))
	for _, coluna := range info.Columns {
		out[coluna] = struct{}{}
	}
	return out, nil
}

func isASCIILetterOrUnderscore(b byte) bool {
	return b == '_' || (b >= 'A' && b <= 'Z') || (b >= 'a' && b <= 'z')
}

func isASCIIAlphanumericOrUnderscore(b byte) bool {
	return isASCIILetterOrUnderscore(b) || (b >= '0' && b <= '9')
}

func consumePythonWhitespace(texto string, pos int) int {
	for pos < len(texto) {
		r, size := utf8.DecodeRuneInString(texto[pos:])
		if !unicode.IsSpace(r) {
			break
		}
		pos += size
	}
	return pos
}

func scanToken(texto string, pos int) (string, int, bool) {
	pos = consumePythonWhitespace(texto, pos)
	if pos >= len(texto) {
		return "", pos, false
	}
	if strings.HasPrefix(texto[pos:], ":=") {
		return ":=", pos + 2, true
	}
	if strings.HasPrefix(texto[pos:], "<=") {
		return "<=", pos + 2, true
	}
	if strings.HasPrefix(texto[pos:], ">=") {
		return ">=", pos + 2, true
	}
	if strings.HasPrefix(texto[pos:], "<>") {
		return "<>", pos + 2, true
	}
	b := texto[pos]
	if b == ':' {
		if pos+1 < len(texto) && isASCIILetterOrUnderscore(texto[pos+1]) {
			end := pos + 2
			for end < len(texto) && isASCIIAlphanumericOrUnderscore(texto[end]) {
				end++
			}
			return texto[pos:end], end, true
		}
		return "", pos, false
	}
	if b == '#' {
		if pos+1 < len(texto) && isASCIILetterOrUnderscore(texto[pos+1]) {
			end := pos + 2
			for end < len(texto) && isASCIIAlphanumericOrUnderscore(texto[end]) {
				end++
			}
			return texto[pos:end], end, true
		}
		return "", pos, false
	}
	if isASCIILetterOrUnderscore(b) {
		end := pos + 1
		for end < len(texto) && isASCIIAlphanumericOrUnderscore(texto[end]) {
			end++
		}
		return texto[pos:end], end, true
	}
	if strings.ContainsRune("=<>(),+-", rune(b)) {
		return texto[pos : pos+1], pos + 1, true
	}
	return "", pos, false
}

func tokensExpressao(texto string) ([]string, error) {
	pos := 0
	out := []string{}
	for pos < len(texto) {
		inicio := pos
		tok, end, ok := scanToken(texto, pos)
		if !ok {
			if strings.TrimSpace(texto[pos:]) == "" {
				break
			}
			// A posicao reportada pelo Python e em caracteres, nao bytes.
			charpos := utf8.RuneCountInString(texto[:inicio])
			return nil, recusarExpressao("operador_invalido", fmt.Sprintf("lexico em posicao %d", charpos))
		}
		out = append(out, tok)
		pos = end
	}
	return out, nil
}

func resolverToken(tok string, nomes map[string]string) (string, error) {
	if strings.HasPrefix(tok, "#") {
		if nomes == nil {
			return "", recusarExpressao("names_incompleto", tok)
		}
		resolvido, ok := nomes[tok]
		if !ok {
			return "", recusarExpressao("names_incompleto", tok)
		}
		return resolvido, nil
	}
	return tok, nil
}

func sucessorPython(texto string) string {
	runes := []rune(texto)
	if len(runes) == 0 {
		// O Python levantaria IndexError antes de produzir traducao; nao ha
		// caso alcancavel pelo tokenizador com names bem formado. Manter uma
		// saida totalmente determinada aqui evita panic fora do contrato.
		return ""
	}
	ultimo := runes[len(runes)-1]
	if ultimo != 0xff {
		runes[len(runes)-1] = ultimo + 1
		return string(runes)
	}
	i := len(runes) - 1
	for i >= 0 && runes[i] == 0xff {
		i--
	}
	if i < 0 {
		return string(rune(0xff))
	}
	prefixo := append([]rune(nil), runes[:i]...)
	prefixo = append(prefixo, runes[i]+1)
	return string(prefixo)
}

type parteChave struct {
	nome  string
	op    string
	valor string
}

var operadoresComparacao = map[string]bool{
	"=": true, "<": true, "<=": true, ">": true, ">=": true, "<>": true,
}

func partesChave(expressao string, nomes map[string]string) ([]parteChave, error) {
	toks, err := tokensExpressao(expressao)
	if err != nil {
		return nil, err
	}
	if len(toks) == 0 {
		return nil, recusarExpressao("operador_invalido", "expressao vazia")
	}
	partes := []parteChave{}
	i := 0
	for i < len(toks) {
		if toks[i] == "AND" || toks[i] == "and" {
			i++
			continue
		}
		if toks[i] == "begins_with" {
			if i+5 >= len(toks) || toks[i+1] != "(" || toks[i+3] != "," || toks[i+5] != ")" {
				return nil, recusarExpressao("operador_invalido", "begins_with mal formada")
			}
			nome, err := resolverToken(toks[i+2], nomes)
			if err != nil {
				return nil, err
			}
			valor, err := resolverToken(toks[i+4], nomes)
			if err != nil {
				return nil, err
			}
			partes = append(partes, parteChave{nome: nome, op: "begins_with", valor: valor})
			i += 6
			continue
		}
		if i+1 >= len(toks) {
			return nil, recusarExpressao("operador_invalido", "predicado incompleto")
		}
		nome, err := resolverToken(toks[i], nomes)
		if err != nil {
			return nil, err
		}
		op := toks[i+1]
		if operadoresComparacao[op] {
			if i+2 >= len(toks) {
				return nil, recusarExpressao("operador_invalido", "predicado incompleto")
			}
			valor, err := resolverToken(toks[i+2], nomes)
			if err != nil {
				return nil, err
			}
			partes = append(partes, parteChave{nome: nome, op: op, valor: valor})
			i += 3
		} else {
			return nil, recusarExpressao("operador_invalido", op)
		}
	}
	return partes, nil
}

// TraduzirChave converte KeyConditionExpression em WHERE de particao +
// clustering (sem IF), exatamente como traduzir_chave do Python.
func TraduzirChave(expressao string, nomes map[string]string, tabela string) (Traducao, error) {
	info, err := lookupTabela(tabela)
	if err != nil {
		return Traducao{}, err
	}
	partes, err := partesChave(expressao, nomes)
	if err != nil {
		return Traducao{}, err
	}
	if len(partes) == 0 {
		return Traducao{}, recusarExpressao("operador_invalido", "expressao vazia")
	}
	if len(partes) > 1+len(info.Clustering) {
		return Traducao{}, recusarExpressao("clustering_descontinuo", "mais predicados que colunas de chave")
	}
	condicoes := []string{}
	binds := []string{}
	tipadas := []string{}
	particaoVista := false
	pos := 0
	for _, parte := range partes {
		nome, op, valor := parte.nome, parte.op, parte.valor
		if !colunaExiste(info, nome) {
			return Traducao{}, recusarExpressao("allow_filtering_necessario", nome)
		}
		tipadas = append(tipadas, nome)
		if nome == info.Partition[0] {
			if particaoVista {
				return Traducao{}, recusarExpressao("clustering_descontinuo", "particao repetida")
			}
			if op != "=" {
				return Traducao{}, recusarExpressao("operador_invalido", "particao exige igualdade")
			}
			particaoVista = true
			condicoes = append(condicoes, nome+" = ?")
			binds = append(binds, valor)
			pos = 0
			continue
		}
		idx := indiceClustering(info, nome)
		if idx < 0 {
			return Traducao{}, recusarExpressao("allow_filtering_necessario", nome)
		}
		if idx != pos {
			return Traducao{}, recusarExpressao("clustering_descontinuo", nome)
		}
		pos = idx + 1
		if op == "begins_with" {
			condicoes = append(condicoes, nome+" >= ?", nome+" < ?")
			binds = append(binds, valor, sucessorPython(valor))
		} else {
			condicoes = append(condicoes, nome+" "+op+" ?")
			binds = append(binds, valor)
		}
	}
	var cql *string
	if len(condicoes) > 0 {
		cql = strptr("WHERE " + strings.Join(condicoes, " AND "))
	}
	return novaTraducao(cql, binds, ordemPrimeiraOcorrencia(tipadas), nil, nil, false, false), nil
}

func nomeResolvidoOuErro(tok string, nomes map[string]string) (string, error) {
	return resolverToken(tok, nomes)
}

func emLista(lista []string, nome string) bool {
	for _, item := range lista {
		if item == nome {
			return true
		}
	}
	return false
}

// TraduzirCondicao converte ConditionExpression em IF de LWT. O quarto
// argumento e a flag chave do Python; operacao e variadico para preservar a
// chamada de quatro argumentos do brief, com default update_item, e aceitar
// explicitamente put_item quando necessario.
func TraduzirCondicao(expressao string, nomes map[string]string, tabela string, chave bool, operacaoOpt ...string) (Traducao, error) {
	operacao := "update_item"
	if len(operacaoOpt) > 0 {
		operacao = operacaoOpt[0]
	}
	if operacao != "update_item" && operacao != "put_item" {
		return Traducao{}, recusarExpressao("operador_invalido", operacao)
	}
	if tabela == "engagerise_counters" {
		return Traducao{}, recusarExpressao("lwt_em_counter", "LWT nao coexiste com counter")
	}
	info, err := lookupTabela(tabela)
	if err != nil {
		return Traducao{}, err
	}
	chaveCols := append(append([]string{}, info.Partition...), info.Clustering...)
	toks, err := tokensExpressao(expressao)
	if err != nil {
		return Traducao{}, err
	}
	if len(toks) == 0 {
		return Traducao{}, recusarExpressao("operador_invalido", "expressao vazia")
	}
	if chave && operacao == "put_item" && len(toks) == 4 {
		funcao := toks[0]
		if (funcao == "attribute_not_exists" || funcao == "attribute_exists") && toks[1] == "(" && toks[3] == ")" {
			nome, err := nomeResolvidoOuErro(toks[2], nomes)
			if err != nil {
				return Traducao{}, err
			}
			if emLista(chaveCols, nome) {
				if funcao == "attribute_not_exists" {
					return novaTraducao(strptr("IF NOT EXISTS"), nil, []string{nome}, nil, nil, true, false), nil
				}
				return novaTraducao(strptr("IF EXISTS"), nil, []string{nome}, nil, nil, true, false), nil
			}
		}
	}
	if chave && operacao == "update_item" && len(toks) == 4 {
		funcao := toks[0]
		if funcao == "attribute_exists" && toks[1] == "(" && toks[3] == ")" {
			nome, err := nomeResolvidoOuErro(toks[2], nomes)
			if err != nil {
				return Traducao{}, err
			}
			if emLista(chaveCols, nome) {
				return novaTraducao(strptr("IF EXISTS"), nil, []string{nome}, nil, nil, true, false), nil
			}
		}
	}
	if chave {
		return Traducao{}, recusarExpressao("fora_de_escopo", "chave: apenas attribute_exists/not_exists")
	}
	if len(toks) < 3 {
		return Traducao{}, recusarExpressao("operador_invalido", "predicado incompleto")
	}
	funcao := toks[0]
	if funcao == "attribute_not_exists" {
		if len(toks) > 4 {
			return Traducao{}, recusarExpressao("fora_de_escopo", "condicao composta")
		}
		if len(toks) != 4 || toks[1] != "(" || toks[3] != ")" {
			return Traducao{}, recusarExpressao("operador_invalido", "attribute_not_exists mal formada")
		}
		nome, err := resolverToken(toks[2], nomes)
		if err != nil {
			return Traducao{}, err
		}
		if !colunaExiste(info, nome) {
			return novaTraducao(nil, nil, nil, []string{nome}, nil, true, false), nil
		}
		if operacao == "put_item" && emLista(chaveCols, nome) {
			return novaTraducao(strptr("IF NOT EXISTS"), nil, []string{nome}, nil, nil, true, false), nil
		}
		return novaTraducao(strptr("IF "+nome+" = null"), nil, []string{nome}, nil, nil, true, false), nil
	}
	if funcao == "attribute_exists" {
		if len(toks) > 4 {
			return Traducao{}, recusarExpressao("fora_de_escopo", "condicao composta")
		}
		if len(toks) != 4 || toks[1] != "(" || toks[3] != ")" {
			return Traducao{}, recusarExpressao("operador_invalido", "attribute_exists mal formada")
		}
		nome, err := resolverToken(toks[2], nomes)
		if err != nil {
			return Traducao{}, err
		}
		if !colunaExiste(info, nome) {
			return novaTraducao(nil, nil, nil, []string{nome}, nil, true, false), nil
		}
		if operacao == "put_item" && emLista(chaveCols, nome) {
			return novaTraducao(strptr("IF EXISTS"), nil, []string{nome}, nil, nil, true, false), nil
		}
		return novaTraducao(strptr("IF "+nome+" != null"), nil, []string{nome}, nil, nil, true, false), nil
	}
	if funcao == "begins_with" || funcao == "contains" || funcao == "attribute_type" || funcao == "size" {
		return Traducao{}, recusarExpressao("fora_de_escopo", funcao)
	}
	if funcao == "and" || funcao == "or" || funcao == "not" {
		return Traducao{}, recusarExpressao("fora_de_escopo", funcao)
	}
	if funcao == "(" {
		return Traducao{}, recusarExpressao("fora_de_escopo", "parenteses")
	}
	if len(toks) > 3 {
		return Traducao{}, recusarExpressao("fora_de_escopo", "condicao composta")
	}
	if len(toks) != 3 {
		return Traducao{}, recusarExpressao("operador_invalido", "comparacao mal formada")
	}
	nome, err := resolverToken(funcao, nomes)
	if err != nil {
		return Traducao{}, err
	}
	op := toks[1]
	if !operadoresComparacao[op] {
		return Traducao{}, recusarExpressao("operador_invalido", op)
	}
	valor, err := resolverToken(toks[2], nomes)
	if err != nil {
		return Traducao{}, err
	}
	if !colunaExiste(info, nome) {
		return novaTraducao(nil, nil, nil, []string{nome}, nil, true, false), nil
	}
	if op == "<>" {
		op = "!="
	}
	return novaTraducao(strptr("IF "+nome+" "+op+" ?"), []string{valor}, []string{nome}, nil, nil, true, false), nil
}

func verboExpressao(tok string) bool {
	return tok == "SET" || tok == "REMOVE" || tok == "ADD" || tok == "DELETE"
}

// TraduzirAtualizacao converte UpdateExpression (SET/REMOVE/ADD) em fragmento
// CQL. ADD puro so existe em engagerise_counters, como no Python.
func TraduzirAtualizacao(expressao string, nomes map[string]string, tabela string) (Atualizacao, error) {
	info, err := lookupTabela(tabela)
	if err != nil {
		return Traducao{}, err
	}
	toks, err := tokensExpressao(expressao)
	if err != nil {
		return Traducao{}, err
	}
	if len(toks) == 0 {
		return Traducao{}, recusarExpressao("operador_invalido", "expressao vazia")
	}
	verbos := []string{}
	for _, tok := range toks {
		if verboExpressao(tok) && !emLista(verbos, tok) {
			verbos = append(verbos, tok)
		}
	}
	if emLista(verbos, "DELETE") {
		return Traducao{}, recusarExpressao("fora_de_escopo", "DELETE")
	}
	if emLista(verbos, "ADD") && len(verbos) > 1 {
		return Traducao{}, recusarExpressao("add_misturado", "ADD exige expressao sozinha")
	}
	if emLista(verbos, "ADD") {
		if tabela != "engagerise_counters" {
			return Traducao{}, recusarExpressao("add_fora_de_counter", tabela)
		}
		if len(toks) != 3 || toks[0] != "ADD" {
			return Traducao{}, recusarExpressao("operador_invalido", "ADD exige nome e valor")
		}
		nome, err := resolverToken(toks[1], nomes)
		if err != nil {
			return Traducao{}, err
		}
		if nome != "value" {
			return Traducao{}, recusarExpressao("operador_invalido", "ADD em counter so sobre value")
		}
		return novaTraducao(
			strptr("UPDATE engagerise_counters SET value = value + ? WHERE counter_scope = ? AND counter_name = ?"),
			[]string{toks[2]}, []string{"value"}, nil, []string{"ADD"}, false, true,
		), nil
	}

	sets := []string{}
	removes := []string{}
	binds := []string{}
	tipadas := []string{}
	emAttrs := []string{}
	i := 0
	for i < len(toks) {
		verbo := toks[i]
		if verbo == "SET" {
			i++
			for i < len(toks) && !verboExpressao(toks[i]) {
				if toks[i] == "," {
					i++
					continue
				}
				if i+2 >= len(toks) || toks[i+1] != "=" {
					return Traducao{}, recusarExpressao("operador_invalido", "SET mal formada")
				}
				nome, err := resolverToken(toks[i], nomes)
				if err != nil {
					return Traducao{}, err
				}
				emAttr := !colunaExiste(info, nome)
				if emAttr {
					emAttrs = append(emAttrs, nome)
				} else {
					tipadas = append(tipadas, nome)
				}
				i += 2
				if toks[i] == "if_not_exists" {
					shapeRuim := i+5 >= len(toks) || toks[i+1] != "(" || toks[i+3] != "," || toks[i+5] != ")"
					mesmoNome := false
					if !shapeRuim {
						resolvido, err := resolverToken(toks[i+2], nomes)
						if err != nil {
							return Traducao{}, err
						}
						mesmoNome = resolvido == nome
					}
					if shapeRuim || !mesmoNome {
						return Traducao{}, recusarExpressao("operador_invalido", "if_not_exists mal formada")
					}
					if !emAttr {
						sets = append(sets, nome+" = ?")
						binds = append(binds, toks[i+4])
					}
					i += 6
				} else {
					resolvidoRHS, err := resolverToken(toks[i], nomes)
					if err != nil {
						return Traducao{}, err
					}
					if resolvidoRHS == nome {
						if i+2 >= len(toks) || (toks[i+1] != "+" && toks[i+1] != "-") {
							return Traducao{}, recusarExpressao("operador_invalido", "incremento mal formado")
						}
						if !emAttr {
							sets = append(sets, nome+" = "+nome+" "+toks[i+1]+" ?")
							binds = append(binds, toks[i+2])
						}
						i += 3
					} else {
						if !emAttr {
							sets = append(sets, nome+" = ?")
							binds = append(binds, resolvidoRHS)
						}
						i++
					}
				}
			}
		} else if verbo == "REMOVE" {
			i++
			for i < len(toks) && !verboExpressao(toks[i]) {
				if toks[i] == "," {
					i++
					continue
				}
				nome, err := resolverToken(toks[i], nomes)
				if err != nil {
					return Traducao{}, err
				}
				if !colunaExiste(info, nome) {
					emAttrs = append(emAttrs, nome)
				} else {
					tipadas = append(tipadas, nome)
					removes = append(removes, nome)
				}
				i++
			}
		} else {
			return Traducao{}, recusarExpressao("operador_invalido", verbo)
		}
	}
	if len(sets) == 0 && len(removes) == 0 && len(emAttrs) == 0 {
		return Traducao{}, recusarExpressao("operador_invalido", "expressao vazia")
	}
	partes := []string{}
	if len(sets) > 0 {
		partes = append(partes, "SET "+strings.Join(sets, ", "))
	}
	if len(removes) > 0 {
		partes = append(partes, "REMOVE "+strings.Join(removes, ", "))
	}
	var cql *string
	if len(partes) > 0 {
		cql = strptr("UPDATE " + tabela + " " + strings.Join(partes, " "))
	}
	return novaTraducao(cql, binds, ordemPrimeiraOcorrencia(tipadas), ordemPrimeiraOcorrencia(emAttrs), verbos, false, false), nil
}
