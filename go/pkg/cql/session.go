package cql

import (
	"errors"
	"fmt"

	"github.com/gocql/gocql"
)

// ErrOperacaoDesconhecida is returned when an operation name is not one of the
// levels defined in backend/db/cql_session.py. The message carries the stable
// code operacao_desconhecida, the same code as Python's SessionContractError.
var ErrOperacaoDesconhecida = errors.New("operacao_desconhecida")

// ConsistenciaPara mirrors nivel_para from backend/db/cql_session.py:
// 'escrita' and 'leitura' map to gocql.LocalOne, 'leitura_condicional' maps to
// gocql.LocalQuorum. Any other operation returns ErrOperacaoDesconhecida.
// 'lwt' is not a Consistency here: in gocql LocalSerial is a SerialConsistency,
// so it belongs to ConsistenciaSerialPara.
func ConsistenciaPara(operacao string) (gocql.Consistency, error) {
	switch operacao {
	case "escrita", "leitura":
		return gocql.LocalOne, nil
	case "leitura_condicional":
		return gocql.LocalQuorum, nil
	default:
		return gocql.Any, fmt.Errorf("%w: %q", ErrOperacaoDesconhecida, operacao)
	}
}

// ConsistenciaSerialPara returns the serial consistency for an operation.
// Only 'lwt' is valid and maps to gocql.LocalSerial; any other operation
// returns ErrOperacaoDesconhecida.
func ConsistenciaSerialPara(operacao string) (gocql.SerialConsistency, error) {
	switch operacao {
	case "lwt":
		return gocql.LocalSerial, nil
	default:
		return gocql.SerialConsistency(0), fmt.Errorf("%w: %q", ErrOperacaoDesconhecida, operacao)
	}
}

// OpenSession applies the defaults of configurar_sessao from
// backend/db/cql_session.py to cfg and opens a real gocql session against the
// cluster. It mutates cfg: Consistency becomes gocql.LocalOne,
// SerialConsistency becomes gocql.LocalSerial, and ProtoVersion becomes 4 when
// the caller left it zero. It does not create keyspaces, run DDL or write
// data. On failure it returns the error from cfg.CreateSession() unwrapped.
func OpenSession(cfg *gocql.ClusterConfig) (*gocql.Session, error) {
	cfg.Consistency = gocql.LocalOne
	cfg.SerialConsistency = gocql.LocalSerial
	if cfg.ProtoVersion == 0 {
		cfg.ProtoVersion = 4
	}
	return cfg.CreateSession()
}
