package adapter

// Testes da fatia T038c: TTL table-level genuíno, DescribeTable read-only e as
// recusas estáveis Create/Update/Delete em modo CQL. Cada teste live usa um
// keyspace exclusivo, criado e dropado pelo próprio teste. Nenhum teste toca o
// keyspace de contrato nem altera os testes DynamoDB-shaped pré-existentes.

import (
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/lakenbeach/risegen-opencloud/go/pkg/cql"
)

func setupSchemaCQLKeyspace(t *testing.T, keyspace string, statements []string) {
	t.Helper()
	cfg := cql.NewClusterConfig([]string{"127.0.0.1"}, "system", 19042, 10*time.Second)
	sys, err := cql.OpenSession(cfg)
	if err != nil {
		t.Fatalf("OpenSession system: %v", err)
	}
	if err := sys.Query(`CREATE KEYSPACE IF NOT EXISTS ` + keyspace + `
		WITH replication = {'class': 'SimpleStrategy', 'replication_factor': 1}`).Exec(); err != nil {
		sys.Close()
		t.Fatalf("CREATE KEYSPACE: %v", err)
	}
	for _, stmt := range statements {
		if err := sys.Query(stmt).Exec(); err != nil {
			sys.Close()
			t.Fatalf("CREATE TABLE: %v\n%s", err, stmt)
		}
	}
	t.Cleanup(func() {
		if err := sys.Query("DROP KEYSPACE IF EXISTS " + keyspace).Exec(); err != nil {
			t.Errorf("DROP KEYSPACE: %v", err)
		}
		sys.Close()
	})
}

func schemaCQLConfig(keyspace string) map[string]interface{} {
	return map[string]interface{}{
		"provider": "cql",
		"hosts":    "127.0.0.1",
		"port":     float64(19042),
		"keyspace": keyspace,
	}
}

func assertDatabaseCode(t *testing.T, err error, code string) {
	t.Helper()
	if err == nil {
		t.Fatalf("esperado erro com code %s, obtido nil", code)
	}
	dbErr, ok := err.(*DatabaseError)
	if !ok {
		t.Fatalf("esperado *DatabaseError code %s, obtido %T: %v", code, err, err)
	}
	if dbErr.Code != code {
		t.Fatalf("code obtido %q, esperado %q (err=%v)", dbErr.Code, code, err)
	}
}

func TestUpdateTimeToLiveCQLLive(t *testing.T) {
	started := time.Now()
	keyspace := "engagerise_t038c_ttl"
	setupSchemaCQLKeyspace(t, keyspace, []string{
		`CREATE TABLE IF NOT EXISTS ` + keyspace + `.engagerise_comment_replies (
			post_id text,
			comment_id text,
			expires_at timestamp,
			attrs text,
			PRIMARY KEY ((post_id), comment_id)
		)`,
	})
	config := schemaCQLConfig(keyspace)

	// Enabled=true sem override usa a retenção documentada da única tabela em
	// que o shim legado já ligava TTL inline: 30 dias em comment_replies.
	if err := NativeUpdateTimeToLiveCQL(config, "engagerise_comment_replies", true, "expires_at", nil); err != nil {
		t.Fatalf("NativeUpdateTimeToLiveCQL enable: %v", err)
	}
	assertTTL := func(want int) {
		t.Helper()
		cfg := cql.NewClusterConfig([]string{"127.0.0.1"}, keyspace, 19042, 10*time.Second)
		sess, err := cql.OpenSession(cfg)
		if err != nil {
			t.Fatalf("OpenSession verify: %v", err)
		}
		defer sess.Close()
		got, err := cql.DefaultTTL(sess, keyspace, "engagerise_comment_replies")
		if err != nil {
			t.Fatalf("DefaultTTL verify: %v", err)
		}
		if got != want {
			t.Errorf("default_time_to_live obtido %d, esperado %d", got, want)
		}
	}
	assertTTL(ttlCommentRepliesSeconds)

	// Override aditivo do envelope CQL: 123 segundos sobrepõe a derivação.
	override := 123
	if err := NativeUpdateTimeToLiveCQL(config, "engagerise_comment_replies", true, "expires_at", &override); err != nil {
		t.Fatalf("NativeUpdateTimeToLiveCQL override: %v", err)
	}
	assertTTL(123)

	// Enabled=false zera o default da tabela.
	if err := NativeUpdateTimeToLiveCQL(config, "engagerise_comment_replies", false, "expires_at", nil); err != nil {
		t.Fatalf("NativeUpdateTimeToLiveCQL disable: %v", err)
	}
	assertTTL(0)

	// Nome fora do contrato DDL: recusa estável tabela_desconhecida.
	err := NativeUpdateTimeToLiveCQL(config, "engagerise_inexistente", true, "expires_at", nil)
	assertDatabaseCode(t, err, "tabela_desconhecida")
	t.Logf("TestUpdateTimeToLiveCQLLive durou %s", time.Since(started))
}

func TestDescribeTableCQLLive(t *testing.T) {
	started := time.Now()
	keyspace := "engagerise_t038c_desc"
	setupSchemaCQLKeyspace(t, keyspace, []string{
		`CREATE TABLE IF NOT EXISTS ` + keyspace + `.engagerise_campaign_posts (
			campaign_id text,
			post_id text,
			published_at timestamp,
			attrs text,
			PRIMARY KEY ((campaign_id), post_id)
		)`,
	})
	config := schemaCQLConfig(keyspace)

	desc, err := NativeDescribeTableCQL(config, "engagerise_campaign_posts")
	if err != nil {
		t.Fatalf("NativeDescribeTableCQL: %v", err)
	}
	if desc["TableName"] != "engagerise_campaign_posts" || desc["TableStatus"] != "ACTIVE" {
		t.Errorf("nome/status divergem: %#v", desc)
	}
	wantKeySchema := []map[string]interface{}{
		{"AttributeName": "campaign_id", "KeyType": "HASH"},
		{"AttributeName": "post_id", "KeyType": "RANGE"},
	}
	if !reflect.DeepEqual(desc["KeySchema"], wantKeySchema) {
		t.Errorf("KeySchema obtido %#v, esperado %#v", desc["KeySchema"], wantKeySchema)
	}
	if !reflect.DeepEqual(desc["CQLPartitionKey"], []string{"campaign_id"}) {
		t.Errorf("partition do contrato diverge: %#v", desc["CQLPartitionKey"])
	}
	if !reflect.DeepEqual(desc["CQLClusteringColumns"], []string{"post_id"}) {
		t.Errorf("clustering do contrato diverge: %#v", desc["CQLClusteringColumns"])
	}
	if _, exists := desc["ItemCount"]; exists {
		t.Errorf("ItemCount não existe em CQL e deve ser omitido: %#v", desc["ItemCount"])
	}
	if desc["ItemCountOmittedReason"] == "" {
		t.Error("omissão de ItemCount deve ser documentada no envelope")
	}

	_, err = NativeDescribeTableCQL(config, "engagerise_inexistente")
	assertDatabaseCode(t, err, "tabela_desconhecida")
	t.Logf("TestDescribeTableCQLLive durou %s", time.Since(started))
}

func TestSchemaMutationsCQLForaDeEscopo(t *testing.T) {
	for name, err := range map[string]error{
		"create": NativeCreateTableCQL(),
		"update": NativeUpdateTableCQL(),
		"delete": NativeDeleteTableCQL(),
	} {
		assertDatabaseCode(t, err, "fora_de_escopo")
		dbErr := err.(*DatabaseError)
		if !strings.Contains(dbErr.Message, "contrato DDL versionado") || !strings.Contains(dbErr.Message, "migrations") {
			t.Errorf("%s: mensagem não documenta o racional: %q", name, dbErr.Message)
		}
	}
}

func TestDeriveTTLSecondsContrato(t *testing.T) {
	cases := map[string]int{
		"engagerise_comment_replies": ttlCommentRepliesSeconds,
		"engagerise_oauth_codes":     ttlOAuthCodeSeconds,
		"engagerise_oauth_tokens":    ttlOAuthRefreshSeconds,
	}
	for table, want := range cases {
		got, err := deriveTTLSeconds(table, "expires_at", nil)
		if err != nil {
			t.Errorf("%s: deriveTTLSeconds: %v", table, err)
		}
		if got != want {
			t.Errorf("%s: TTL obtido %d, esperado %d", table, got, want)
		}
	}
	override := 42
	got, err := deriveTTLSeconds("engagerise_users", "expires_at", &override)
	if err != nil || got != 42 {
		t.Errorf("override explícito: obtido %d err=%v, esperado 42 nil", got, err)
	}
	if _, err := deriveTTLSeconds("engagerise_users", "expires_at", nil); err == nil {
		t.Error("tabela sem retenção documentada e sem override deveria falhar")
	}
	if _, err := deriveTTLSeconds("engagerise_oauth_codes", "outro_atributo", nil); err == nil {
		t.Error("AttributeName fora de expires_at sem override deveria falhar")
	}
	zero := 0
	if _, err := deriveTTLSeconds("engagerise_oauth_codes", "expires_at", &zero); err == nil {
		t.Error("override zero deveria falhar quando Enabled=true")
	}
}

func TestSchemaCQLProviderDispatchBoundary(t *testing.T) {
	// A decisão de modo é a fronteira inteira do comportamento legado: config
	// DynamoDB-shaped não entra no caminho CQL, então os exports seguem o mesmo
	// fluxo anterior em main.go. Os testes DynamoDB-shaped pré-existentes (que
	// dependem do serviço local em 18000) continuam com seu status inalterado.
	dynamoConfig := map[string]interface{}{
		"provider": "aws",
		"endpoint": "http://localhost:18000",
		"region":   "us-east-1",
	}
	if UsesCQLProvider(dynamoConfig) {
		t.Error("config DynamoDB-shaped foi classificada como CQL")
	}
	if !UsesCQLProvider(schemaCQLConfig("engagerise_t038c_sem_sessao")) {
		t.Error("config provider=cql não foi classificada como CQL")
	}
	if !UsesCQLProvider(map[string]interface{}{"endpoint": "cql://127.0.0.1", "keyspace": "engagerise"}) {
		t.Error("endpoint cql:// não foi classificado como CQL")
	}
}
