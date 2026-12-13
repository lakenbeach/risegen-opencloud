package adapter

// Caminho CQL dos 5 exports de schema/TTL (spec 009, T038c).
//
// Decisão de arquitetura registrada aqui porque ela é intencional, não uma
// lacuna: CreateTable/UpdateTable/DeleteTable são recusados em modo CQL. O
// schema Cassandra é propriedade do contrato DDL versionado e entra por
// migrations revistadas; uma API de dados/diagnóstico não pode criar, mutar ou
// destruir tabelas por fora desse contrato. Em modo DynamoDB o dispatch em
// main.go nem entra neste arquivo, preservando byte-a-byte o caminho legado.
//
// TTL é a exceção operacional genuína porque o shim legado de diagnóstico já
// atravessa a ponte. O caminho de produção Python grava TTL por célula
// (T019/T034); este export aplica o equivalente CQL-nativo em nível de tabela
// para diagnóstico. Os mecanismos coexistem porque um USING TTL explícito na
// escrita sobrepõe o default da tabela para aquela célula.

import (
	"errors"
	"fmt"
	"sort"
	"time"

	"github.com/gocql/gocql"

	"github.com/lakenbeach/risegen-opencloud/go/pkg/cql"
)

// UsesCQLProvider reports whether a provider config selects the CQL path. The
// schema exports are client-level (there is no table handle yet), so main.go
// uses the same provider/endpoint rule as OpenTableFromProviderConfig.
func UsesCQLProvider(config map[string]interface{}) bool {
	return readSettings(config).isCQL()
}

func schemaOutOfScope(operation string) error {
	return &DatabaseError{
		Code:    "fora_de_escopo",
		Message: fmt.Sprintf("%s CQL fora de escopo: schema é gerido pelo contrato DDL versionado (migrations), não pela API de dados", operation),
		Err:     errors.New("fora_de_escopo"),
	}
}

// NativeCreateTableCQL é a recusa estável e documentada de create-table em
// modo CQL. Não é no-op nem preguiça: criar schema por API contornaria o
// contrato DDL versionado e as migrations que são a única autoridade de schema.
func NativeCreateTableCQL() error {
	return schemaOutOfScope("create_table")
}

// NativeUpdateTableCQL é a recusa estável de update-table em modo CQL, pelo
// mesmo contrato: billing/throughput e índices DynamoDB não existem como
// conceito de schema CQL; alterações de schema pertencem às migrations.
func NativeUpdateTableCQL() error {
	return schemaOutOfScope("update_table")
}

// NativeDeleteTableCQL é a recusa estável de delete-table em modo CQL. Dropar
// tabela é uma migration destrutiva revistada, jamais uma operação da API de
// dados/diagnóstico.
func NativeDeleteTableCQL() error {
	return schemaOutOfScope("delete_table")
}

func classifySchemaCQL(err error) error {
	if err == nil {
		return nil
	}
	var dbErr *DatabaseError
	if errors.As(err, &dbErr) {
		return err
	}
	switch {
	case errors.Is(err, cql.ErrTabelaDesconhecida):
		return &DatabaseError{
			Code:    "tabela_desconhecida",
			Message: "tabela não consta do contrato DDL versionado",
			Err:     err,
		}
	case errors.Is(err, cql.ErrTabelaNaoEncontrada):
		return &DatabaseError{
			Code:    "NOT_FOUND",
			Message: "tabela do contrato não existe fisicamente no keyspace",
			Err:     err,
		}
	case errors.Is(err, cql.ErrIdentificadorInvalido):
		return &DatabaseError{Code: "INVALID_CONFIG", Message: err.Error(), Err: err}
	case errors.Is(err, cql.ErrTTLInvalido):
		return &DatabaseError{Code: "invalid_input", Message: err.Error(), Err: err}
	}
	return &DatabaseError{Code: "UNKNOWN", Message: "operação de schema CQL falhou", Err: err}
}

func contractTable(tableName string) (cql.ContractTable, error) {
	contract, err := cql.ContractTableByName(tableName)
	if err != nil {
		return cql.ContractTable{}, classifySchemaCQL(err)
	}
	return contract, nil
}

// openSchemaCQLSession duplica apenas a abertura de sessão de openTableCQL:
// os exports de schema são client-level e não podem depender de uma tabela já
// aberta/descoberta. A sessão é curta e fechada pelo chamador.
func openSchemaCQLSession(config map[string]interface{}) (*gocql.Session, string, error) {
	settings := readSettings(config)
	keyspace := settings.Keyspace
	if keyspace == "" {
		return nil, "", &DatabaseError{Code: "INVALID_CONFIG", Message: "keyspace is required for provider cql"}
	}
	if err := cql.ValidarIdentificador(keyspace); err != nil {
		return nil, "", &DatabaseError{Code: "INVALID_CONFIG", Message: err.Error(), Err: err}
	}
	hosts := settings.Hosts
	if len(hosts) == 0 {
		hosts = []string{"127.0.0.1"}
	}
	port := settings.Port
	if port == 0 {
		port = 9042
	}
	cfg := cql.NewClusterConfig(hosts, keyspace, port, 10*time.Second)
	if settings.Username != "" {
		cfg.Authenticator = gocql.PasswordAuthenticator{Username: settings.Username, Password: settings.Password}
	}
	sess, err := cql.OpenSession(cfg)
	if err != nil {
		return nil, "", &DatabaseError{Code: "OPEN_COLLECTION", Message: "failed to open CQL session", Err: err}
	}
	return sess, keyspace, nil
}

func dynamoAttributeType(cqlType string) string {
	switch cqlType {
	case "blob":
		return "B"
	case "int", "bigint", "smallint", "tinyint", "varint", "counter", "float", "double", "decimal":
		return "N"
	default:
		return "S"
	}
}

func keySchemaFromContract(contract cql.ContractTable, physical map[string]string) ([]map[string]interface{}, []map[string]interface{}) {
	keySchema := make([]map[string]interface{}, 0, 2)
	attributeDefinitions := make([]map[string]interface{}, 0, 2)
	appendKey := func(name, keyType string) {
		keySchema = append(keySchema, map[string]interface{}{
			"AttributeName": name,
			"KeyType":       keyType,
		})
		attributeDefinitions = append(attributeDefinitions, map[string]interface{}{
			"AttributeName": name,
			"AttributeType": dynamoAttributeType(physical[name]),
		})
	}
	if len(contract.Partition) > 0 {
		appendKey(contract.Partition[0], "HASH")
	}
	// DynamoDB-shaped KeySchema comporta no máximo um RANGE. O contrato CQL tem
	// algumas tabelas denormalizadas com clustering composto; a lista completa é
	// exposta separadamente em CQLClusteringColumns e aqui entra o primeiro
	// clustering, preservando o consumidor boto3-shaped do diagnóstico.
	if len(contract.Clustering) > 0 {
		appendKey(contract.Clustering[0], "RANGE")
	}
	return keySchema, attributeDefinitions
}

// NativeDescribeTableCQL é introspecção read-only genuína para diagnóstico.
// Ele lê system_schema.tables/columns do keyspace, mas a forma de chave vem do
// contrato DDL versionado (não de uma inferência nova). ItemCount é omitido de
// propósito: Cassandra não mantém contador de itens por tabela, então fabricar
// o campo boto3 seria dado inventado.
func NativeDescribeTableCQL(config map[string]interface{}, tableName string) (map[string]interface{}, error) {
	contract, err := contractTable(tableName)
	if err != nil {
		return nil, err
	}
	sess, keyspace, err := openSchemaCQLSession(config)
	if err != nil {
		return nil, err
	}
	defer sess.Close()

	physical, err := cql.InspectSystemTable(sess, keyspace, tableName)
	if err != nil {
		return nil, classifySchemaCQL(err)
	}
	keySchema, attributeDefinitions := keySchemaFromContract(contract, physical.Columns)

	columnNames := make([]string, 0, len(physical.Columns))
	for name := range physical.Columns {
		columnNames = append(columnNames, name)
	}
	sort.Strings(columnNames)
	columns := make([]map[string]interface{}, 0, len(columnNames))
	for _, name := range columnNames {
		columns = append(columns, map[string]interface{}{
			"AttributeName": name,
			"CQLType":       physical.Columns[name],
		})
	}

	return map[string]interface{}{
		"TableName":              tableName,
		"TableStatus":            "ACTIVE",
		"KeySchema":              keySchema,
		"AttributeDefinitions":   attributeDefinitions,
		"Columns":                columns,
		"CQLPartitionKey":        copyStringsForEnvelope(contract.Partition),
		"CQLClusteringColumns":   copyStringsForEnvelope(contract.Clustering),
		"DefaultTimeToLive":      physical.DefaultTTL,
		"ItemCountOmittedReason": "cassandra_cql_nao_mantem_item_count",
	}, nil
}

func copyStringsForEnvelope(in []string) []string {
	out := make([]string, len(in))
	copy(out, in)
	return out
}

const (
	secondsPerDay            = 24 * 60 * 60
	ttlCommentRepliesSeconds = 30 * secondsPerDay
	ttlOAuthCodeSeconds      = 300
	ttlOAuthRefreshSeconds   = 90 * secondsPerDay
)

// diagnosticTTLDefaults deriva o default table-level das retenções documentadas
// das três tabelas em que o shim legado liga TTL. engagerise_oauth_tokens mistura
// access (1h) e refresh (90d); o default usa o teto de 90d porque um default de
// diagnóstico nunca deve expirar uma linha antes da intenção do writer. O caminho
// de produção escreve o TTL exato por célula, que sobrepõe este default.
var diagnosticTTLDefaults = map[string]int{
	"engagerise_comment_replies": ttlCommentRepliesSeconds,
	"engagerise_oauth_codes":     ttlOAuthCodeSeconds,
	"engagerise_oauth_tokens":    ttlOAuthRefreshSeconds,
}

// deriveTTLSeconds resolve o scalar exigido pelo ALTER table-level. A API boto3
// carrega apenas Enabled/AttributeName; por isso o envelope CQL aceita um campo
// aditivo TTLSeconds/ttl_seconds como override explícito. Sem override, só as
// tabelas cuja retenção está documentada no shim legado têm derivação fechada.
func deriveTTLSeconds(tableName, attributeName string, override *int) (int, error) {
	if override != nil {
		if *override <= 0 {
			return 0, &DatabaseError{Code: "invalid_input", Message: "TTLSeconds deve ser positivo quando Enabled=true"}
		}
		return *override, nil
	}
	if attributeName != "expires_at" {
		return 0, &DatabaseError{
			Code:    "invalid_input",
			Message: "TTL CQL table-level só é derivável para AttributeName expires_at; informe TTLSeconds explícito",
		}
	}
	seconds, ok := diagnosticTTLDefaults[tableName]
	if !ok {
		return 0, &DatabaseError{
			Code:    "invalid_input",
			Message: "não há retenção table-level derivável para esta tabela; informe TTLSeconds explícito",
		}
	}
	return seconds, nil
}

// NativeUpdateTimeToLiveCQL executa de verdade ALTER TABLE ... WITH
// default_time_to_live e verifica system_schema.tables. Enabled=false grava 0.
// Enabled=true exige um scalar: override explícito aditivo ou a retenção
// documentada das tabelas atendidas pelo shim legado.
func NativeUpdateTimeToLiveCQL(config map[string]interface{}, tableName string, enabled bool, attributeName string, override *int) error {
	if _, err := contractTable(tableName); err != nil {
		return err
	}
	seconds := 0
	if enabled {
		var err error
		seconds, err = deriveTTLSeconds(tableName, attributeName, override)
		if err != nil {
			return err
		}
	}
	sess, keyspace, err := openSchemaCQLSession(config)
	if err != nil {
		return err
	}
	defer sess.Close()
	if err := cql.SetDefaultTTL(sess, keyspace, tableName, seconds); err != nil {
		return classifySchemaCQL(err)
	}
	return nil
}
